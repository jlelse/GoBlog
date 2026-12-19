package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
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
	cspHeader    = "Content-Security-Policy"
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
	if a.logf != nil {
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
	var onion *http.Server
	var onionDone chan struct{}
	if a.cfg.Server.Tor {
		onion = newOnionServer(finalHandler)
		onionDone = make(chan struct{})
		go func() {
			defer close(onionDone)
			if err := a.startOnionService(onion); err != nil {
				a.error("Tor failed", "err", err)
			}
		}()
	}
	// Start server
	if a.cfg.Server.HTTPSRedirect {
		httpServer := &http.Server{
			Handler:           http.HandlerFunc(a.redirectToHTTPS),
			Addr:              ":" + strconv.Itoa(a.cfg.Server.HTTPSRedirectPort),
			ReadHeaderTimeout: 1 * time.Minute,
			ReadTimeout:       10 * time.Minute,
			WriteTimeout:      10 * time.Minute,
		}
		if a.cfg.Server.HTTPSRedirectPort == 0 {
			httpServer.Addr = ":80"
		}
		a.shutdown.Add(a.shutdownServer(httpServer, "http server"))
		go func() {
			if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				a.error("Failed to start HTTP server", "err", err)
			}
		}()
	}
	// Start internal health check server
	if hca := a.cfg.Server.HealthCheckAddress; hca != "" {
		healthMux := http.NewServeMux()
		healthMux.HandleFunc(healthPath, a.serveHealth)
		healthServer := &http.Server{
			Addr:              hca,
			Handler:           healthMux,
			ReadHeaderTimeout: 1 * time.Minute,
		}
		a.shutdown.Add(a.shutdownServer(healthServer, "health check server"))
		go func() {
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
	a.shutdown.Add(func() {
		var servers sync.WaitGroup
		if onion != nil {
			servers.Go(a.shutdownServer(onion, "tor"))
			servers.Go(func() {
				select {
				case <-onionDone:
				case <-time.After(5 * time.Second):
					a.error("Timed out waiting for Tor to stop")
				}
			})
		}
		servers.Go(a.shutdownServer(s, "main server"))
		servers.Wait()
		a.closeHTTPLog()
	})
	s.Addr = net.JoinHostPort(a.cfg.Server.listenHost, strconv.Itoa(a.cfg.Server.Port))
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
					a.serveError(ww, r, "", http.StatusInternalServerError)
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
	if a.socialImagesEnabled() {
		socialImage := alicePrivate.Append(a.CacheMiddleware, noIndexHeader).ThenFunc(a.serveSocialImage)
		fallback = a.socialImageMiddleware(socialImage, fallback)
	}

	lookup := newRouteLookup(a.db)
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			a.serveNotAllowed(w, r)
			return
		}
		path := r.URL.Path
		match, err := lookup(r.Context(), path)
		if err != nil {
			a.error("Failed to scan posts/aliases/redirects", "err", err)
			a.serveError(w, r, "", http.StatusInternalServerError)
			return
		}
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
		// Check social images, dynamic template assets and regex redirects.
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
