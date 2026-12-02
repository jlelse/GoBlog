package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/dchest/captcha"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/justinas/alice"
	"go.goblog.app/app/pkgs/bodylimit"
	"go.goblog.app/app/pkgs/httpcompress"
	"go.goblog.app/app/pkgs/maprouter"
	"go.goblog.app/app/pkgs/plugintypes"
)

const (
	contentType  = "Content-Type"
	userAgent    = "User-Agent"
	appUserAgent = "GoBlog/1.0"

	blogKey       contextKey = "blog"
	pathKey       contextKey = "httpPath"
	altAddressKey contextKey = "altAddress"
)

func (a *goBlog) serverHandler() http.Handler {
	h := alice.New()
	h = h.Append(bodylimit.BodyLimit(100 * bodylimit.MB))
	h = h.Append(middleware.Heartbeat(pingPath))
	if a.cfg.Server.Logging {
		h = h.Append(a.logMiddleware)
	}
	h = h.Append(middleware.Recoverer, httpcompress.CompressMiddleware)
	if a.cfg.Server.SecurityHeaders {
		h = h.Append(a.securityHeaders)
	}
	// Finally...
	return h.Then(a.wrapPluginMiddlewares(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if router := a.getRouter(); router != nil {
			router.ServeHTTP(w, r)
			return
		}
		a.serveError(w, r, "", http.StatusServiceUnavailable)
	})))
}

func (a *goBlog) startServer() (err error) {
	a.info("Start server(s)...")
	a.reloadRouter()
	finalHandler := a.serverHandler()
	// Start Onion service
	if a.cfg.Server.Tor {
		go func() {
			if err := a.startOnionService(finalHandler); err != nil {
				a.error("Tor failed", "err", err)
			}
		}()
	}
	// Start server
	if a.cfg.Server.HTTPSRedirect {
		go func() {
			// Start HTTP server for redirects
			h := http.Handler(http.HandlerFunc(a.redirectToHTTPS))
			redirectPort := a.cfg.Server.HTTPSRedirectPort
			if redirectPort == 0 {
				redirectPort = 80
			}
			httpServer := &http.Server{
				Addr:              ":" + strconv.Itoa(redirectPort),
				Handler:           h,
				ReadHeaderTimeout: 1 * time.Minute,
				ReadTimeout:       10 * time.Minute,
				WriteTimeout:      10 * time.Minute,
			}
			a.shutdown.Add(a.shutdownServer(httpServer, "http server"))
			if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				a.error("Failed to start HTTP server", "err", err)
			}
		}()
	}
	// Start internal health check server
	if hca := a.cfg.Server.HealthCheckAddress; hca != "" {
		go func() {
			healthMux := http.NewServeMux()
			healthMux.HandleFunc(healthPath, a.serveHealth)
			healthServer := &http.Server{
				Addr:              hca,
				Handler:           healthMux,
				ReadHeaderTimeout: 1 * time.Minute,
			}
			a.shutdown.Add(a.shutdownServer(healthServer, "health check server"))
			if err := healthServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				a.error("Failed to start health check server", "err", err)
			}
		}()
	}
	s := &http.Server{
		Handler:           finalHandler,
		ReadHeaderTimeout: 1 * time.Minute,
		ReadTimeout:       10 * time.Minute,
		WriteTimeout:      10 * time.Minute,
	}
	a.shutdown.Add(a.shutdownServer(s, "main server"))
	s.Addr = ":" + strconv.Itoa(a.cfg.Server.Port)
	if a.cfg.Server.PublicHTTPS {
		s.TLSConfig = a.getCertManager().TLSConfig()
		err = s.ListenAndServeTLS("", "")
	} else if a.cfg.Server.manualHTTPS {
		err = s.ListenAndServeTLS(a.cfg.Server.HTTPSCert, a.cfg.Server.HTTPSKey)
	} else {
		err = s.ListenAndServe()
	}
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func (a *goBlog) shutdownServer(s *http.Server, name string) func() {
	return func() {
		toc, c := context.WithTimeout(context.Background(), 5*time.Second)
		defer c()
		if err := s.Shutdown(toc); err != nil {
			a.error("Error on server shutdown (%v): %v", name, err)
		}
		a.info("Stopped server", "name", name)
	}
}

func (a *goBlog) redirectToHTTPS(w http.ResponseWriter, r *http.Request) {
	requestHost, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		requestHost = r.Host
	}
	w.Header().Set("Connection", "close")
	target := fmt.Sprintf("https://%s%s", requestHost, r.URL.RequestURI())
	if !a.isLocalURL(target) {
		target = a.getFullAddress(r.URL.RequestURI())
	}
	http.Redirect(w, r, target, http.StatusMovedPermanently)
}

const (
	paginationPath = "/page/{page:[0-9-]+}"
	feedPath       = ".{feed:(rss|json|atom|min\\.rss|min\\.json|min\\.atom)}"
)

func (a *goBlog) reloadRouter() {
	router := a.buildRouter()
	a.routerMu.Lock()
	a.d = router
	a.routerMu.Unlock()
}

// getRouter returns the current router. It is safe to call while reloadRouter
// swaps it.
func (a *goBlog) getRouter() http.Handler {
	a.routerMu.RLock()
	defer a.routerMu.RUnlock()
	return a.d
}

func (a *goBlog) serveReloadRouter(w http.ResponseWriter, r *http.Request) {
	a.reloadRouter()
	http.Redirect(w, r, "/", http.StatusFound)
}

func (a *goBlog) buildRouter() http.Handler {
	mapRouter := &maprouter.MapRouter{
		Handlers: map[string]http.Handler{},
	}
	if shn := a.cfg.Server.shortPublicHost; shn != "" {
		mapRouter.Handlers[shn] = http.HandlerFunc(a.redirectShortDomain)
	}
	if mhn := a.cfg.Server.mediaHost; mhn != "" && !a.isPrivate() {
		mr := chi.NewMux()

		mr.Use(middleware.RedirectSlashes)
		mr.Use(middleware.CleanPath)

		mr.Group(a.mediaFilesRouter)

		mapRouter.Handlers[mhn] = mr
	}

	// Default router
	r := chi.NewMux()

	// Check alt addresses
	r.Use(a.checkAltAddress)

	// Basic middleware
	r.Use(middleware.RedirectSlashes)
	r.Use(middleware.CleanPath)

	// Tor
	if a.cfg.Server.Tor {
		r.Use(a.addOnionLocation)
	}

	// Cache
	if cache := a.cfg.Cache; cache != nil && !cache.Enable {
		r.Use(middleware.NoCache)
	}

	// No Index Header
	if a.isPrivate() {
		r.Use(noIndexHeader)
	}

	// Login and captcha middleware
	r.Use(a.checkIsLogin)
	r.Use(a.checkIsCaptcha)

	// Login
	r.Group(a.loginRouter)

	// Micropub
	r.Route(micropubPath, a.micropubRouter)

	// Fediverse OAuth / IndieAuth
	r.Group(a.oauthRouter)

	// ActivityPub and stuff
	r.Group(a.activityPubRouter)

	// Webmentions
	r.Route(webmentionPath, a.webmentionsRouter)

	// Notifications
	r.Route(notificationsPath, a.notificationsRouter)

	// Assets
	r.Group(a.assetsRouter)

	// Static files
	r.Group(a.staticFilesRouter)

	// Media files
	r.Route("/m", a.mediaFilesRouter)

	// Profile image
	r.Group(a.profileImageRouter)

	// Other routes
	r.Route("/-", a.otherRoutesRouter)

	// Captcha
	r.Handle("/captcha/*", captcha.Server(500, 250))

	// Blogs
	for blog, blogConfig := range a.cfg.Blogs {
		r.Group(a.blogRouter(blog, blogConfig))
	}

	// Sitemap
	r.With(a.privateModeHandler, cacheLoggedIn, publicCache, a.CacheMiddleware).Get(sitemapPath, a.serveSitemap)

	// llms.txt
	r.With(a.privateModeHandler, cacheLoggedIn, publicCache, a.CacheMiddleware).Get(llmsTxtPath, a.serveLlmsTxt)

	// IndexNow
	if a.indexNowEnabled() {
		if inkey := a.indexNowKey(); len(inkey) > 0 {
			r.With(cacheLoggedIn, publicCache, a.CacheMiddleware).Get("/"+string(inkey)+".txt", a.serveIndexNow)
		}
	}

	// Robots.txt (with cache for 1 hour)
	r.With(middleware.WithValue(cacheExpirationKey, 3600), cacheLoggedIn, publicCache, a.CacheMiddleware).Get(robotsTXTPath, a.serveRobotsTXT)

	// Plugin routes
	a.registerPluginRoutes(r, "")

	r.NotFound(a.servePostsAliasesRedirects())

	r.MethodNotAllowed(a.serveNotAllowed)

	mapRouter.DefaultHandler = r
	return alice.New(headAsGetHandler, fixHTTPHandler).Then(mapRouter)
}

func (a *goBlog) registerPluginRoutes(r chi.Router, blog string) {
	pathPrefix := ""
	if blog != "" {
		if conf := a.cfg.Blogs[blog]; conf != nil {
			pathPrefix = strings.TrimSuffix(conf.getRelativePath(""), "/")
		}
	}
	for _, route := range a.pluginRoutes {
		if route.Blog != blog {
			continue
		}
		path := pathPrefix + route.Path
		handler := a.wrapPluginRouteHandler(route)
		func() {
			defer func() {
				if rec := recover(); rec != nil {
					a.error("Failed to register plugin route", "method", route.Method, "path", path, "err", rec)
				}
			}()
			if route.Method == "" {
				r.Handle(path, handler)
				return
			}
			r.Method(route.Method, path, handler)
		}()
	}
}

func (a *goBlog) wrapPluginRouteHandler(route plugintypes.Route) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler {
					panic(rec)
				}
				a.error("Plugin route panicked", "method", route.Method, "path", route.Path, "err", rec)
				if ww.Status() == 0 {
					a.ServeError(ww, r, "", http.StatusInternalServerError)
				}
			}
		}()
		route.Handler.ServeHTTP(ww, r)
	})
}

func (a *goBlog) servePostsAliasesRedirects() http.HandlerFunc {
	alicePrivate := alice.New(a.privateModeHandler)
	publicPost := alicePrivate.Append(a.checkActivityStreamsRequest, a.CacheMiddleware).ThenFunc(a.servePost)
	protectedPost := a.authMiddleware(http.HandlerFunc(a.servePost))
	gone := alicePrivate.Append(a.CacheMiddleware).ThenFunc(a.serve410)
	fallback := alice.New(publicCache, a.checkTemplateAssets, a.CacheMiddleware, a.checkRegexRedirects).ThenFunc(a.serve404)

	type route struct {
		kind, value, visibility, blog string
		status                        int
	}
	// Limit just the routing query; rendering can issue further reads.
	slots := make(chan struct{}, readPoolLimit())
	lookup := func(ctx context.Context, path string) (result route, err error) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-ctx.Done():
			return result, ctx.Err()
		}
		row, err := a.db.QueryRowContext(ctx, `
		-- normal posts
		select 'post', status, visibility, 200, blog from posts where path = @path
		union all
		-- short paths
		select 'alias', path, '', 301, '' from shortpath where printf('/s/%x', id) = @path
		union all
		-- post aliases
		select 'alias', path, '', 302, '' from post_parameters where parameter = 'aliases' and value = @path
		union all
		-- deleted posts
		select 'deleted', '', '', 410, '' from deleted where path = @path
		-- just select the first result
		limit 1
		`, sql.Named("path", path))
		if err != nil {
			return result, err
		}
		err = row.Scan(&result.kind, &result.value, &result.visibility, &result.status, &result.blog)
		return result, err
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			a.serveNotAllowed(w, r)
			return
		}
		path := r.URL.Path
		match, err := lookup(r.Context(), path)
		if err != nil {
			if !errors.Is(err, sql.ErrNoRows) {
				// Error
				a.error("Failed to scan posts/aliases/redirects", "err", err)
				a.serveError(w, r, "", http.StatusInternalServerError)
				return
			}
			// No result, continue...
		} else {
			// Found post or alias
			switch match.kind {
			case "post":
				// Check status
				switch postStatus(match.value) {
				case statusPublished:
					// Check visibility
					visibility := postVisibility(match.visibility)
					switch visibility {
					case visibilityPublic, visibilityUnlisted:
						if visibility == visibilityPublic && path != a.getRelativePath(match.blog, "") {
							r = r.WithContext(context.WithValue(r.Context(), publicCacheKey, true))
						}
						publicPost.ServeHTTP(w, r)
					default: // private, etc.
						protectedPost.ServeHTTP(w, r)
					}
					return
				case statusPublishedDeleted:
					if a.isLoggedIn(r) {
						a.servePost(w, r)
						return
					}
					gone.ServeHTTP(w, r)
					return
				default: // draft, scheduled, etc.
					protectedPost.ServeHTTP(w, r)
					return
				}
			case "alias":
				// Is alias, redirect
				alicePrivate.Append(cacheLoggedIn, a.CacheMiddleware).ThenFunc(func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, match.value, match.status)
				}).ServeHTTP(w, r)
				return
			case "deleted":
				// Is deleted, serve 410
				gone.ServeHTTP(w, r)
				return
			}
		}
		// No post, check template assets (dynamically registered), regex redirects or serve 404 error
		fallback.ServeHTTP(w, r)
	}
}

func (a *goBlog) getAppRouter() http.Handler {
	for {
		// Wait until router is ready
		if router := a.getRouter(); router != nil {
			return router
		}
		time.Sleep(time.Millisecond * 100)
	}
}

// Middleware that checks if the request is to an alt address.
func (a *goBlog) checkAltAddress(next http.Handler) http.Handler {
	hosts := make(map[string]string, len(a.cfg.Server.AltAddresses))
	for _, address := range a.cfg.Server.AltAddresses {
		host := getHost(address)
		if _, ok := hosts[host]; !ok {
			hosts[host] = address
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		altAddress := ""
		if r.Host != "" {
			altAddress = hosts[r.Host]
		}
		if altAddress != "" {
			// Allow ActivityStreams requests
			if a.apEnabled() && (a.isActivityStreamsRequest(r) ||
				r.URL.Path == "/.well-known/webfinger" ||
				r.URL.Path == "/.well-known/host-meta" ||
				r.URL.Path == "/.well-known/nodeinfo" ||
				r.URL.Path == "/nodeinfo") {
				// Set request context values
				rc := context.WithValue(
					context.WithValue(r.Context(), asRequestKey, true),
					altAddressKey, altAddress,
				)
				// Serve ActivityStreams request normally
				next.ServeHTTP(w, r.WithContext(rc))
				return
			}
			// Allow login, settings, Fediverse OAuth / IndieAuth requests
			if r.URL.Path == oauthMetadataPath ||
				r.URL.Path == oauthCreateAppPath ||
				r.URL.Path == oauthAuthorizePath ||
				r.URL.Path == oauthTokenPath ||
				r.URL.Path == oauthRevokePath ||
				r.URL.Path == oauthVerifyCredentialsPath ||
				strings.HasPrefix(r.URL.Path, webAuthnBasePath) ||
				r.URL.Path == oidcLoginPath ||
				r.URL.Path == oidcCallbackPath ||
				r.URL.Path == loginPath ||
				r.URL.Path == logoutPath ||
				strings.HasPrefix(r.URL.Path, settingsPath) ||
				a.isAssetPath(r.URL.Path) {
				// Set altAddress in context for handlers
				rc := context.WithValue(r.Context(), altAddressKey, altAddress)
				next.ServeHTTP(w, r.WithContext(rc))
				return
			}
			// Redirect other requests to main public address
			http.Redirect(w, r, a.getFullAddress(r.URL.RequestURI()), http.StatusPermanentRedirect)
			return
		}
		// Not an alt address, continue normally
		next.ServeHTTP(w, r)
	})
}
