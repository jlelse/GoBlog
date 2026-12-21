package main

import (
	"crypto/rsa"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"code.superseriousbusiness.org/httpsig"
	shutdowner "git.jlel.se/jlelse/go-shutdowner"
	ts "git.jlel.se/jlelse/template-strings"
	ct "github.com/elnormous/contenttype"
	"github.com/go-webauthn/webauthn/webauthn"
	"github.com/kaorimatz/go-opml"
	"github.com/nicholas-fedor/shoutrrr/pkg/router"
	geojson "github.com/paulmach/go.geojson"
	"github.com/samber/go-singleflightx"
	"github.com/tdewolff/minify/v2"
	"github.com/yuin/goldmark/v2/parser"
	"github.com/yuin/goldmark/v2/renderer/html"
	c "go.goblog.app/app/pkgs/cache"
	"go.goblog.app/app/pkgs/plugins"
	"go.goblog.app/app/pkgs/plugintypes"
	"go.goblog.app/app/pkgs/rotatelog"
)

type goBlog struct {
	// ActivityPub
	apPrivateKey       *rsa.PrivateKey
	apPubKeyBytes      []byte
	apSigner           httpsig.Signer
	apSignerNoDigest   httpsig.Signer
	apSignMutex        sync.Mutex
	webfingerResources map[string]*configBlog
	webfingerAccts     map[string]string
	apUserHandle       map[string]string
	apSendInterval     time.Duration
	// Assets
	assetMu        sync.RWMutex
	assetFileNames map[string]string
	assetFiles     map[string]*assetFile
	assetPathSet   map[string]bool
	pageMinifier   *minify.M
	// assetVersion is incremented whenever assets change, so caches that depend on
	// them (like the CSP header) can invalidate.
	assetVersion atomic.Uint64
	csp          *cspBuilder
	cspInit      sync.Once
	// ACME certificate manager
	certMgr     *certManager
	certMgrInit sync.Once
	// Blogroll
	blogrollCacheGroup singleflightx.Group[string, []*opml.Outline]

	// Cache
	cache *cache
	// Config
	cfg *config
	// Database
	db *database
	// Errors
	errorCheckMediaTypes []ct.MediaType
	// Geo
	nominatimGroup singleflightx.Group[string, *geojson.FeatureCollection]
	// Hooks
	pPostHooks     []postHookFunc
	pUpdateHooks   []postHookFunc
	pDeleteHooks   []postHookFunc
	pUndeleteHooks []postHookFunc
	hourlyHooks    []hourlyHookFunc
	// HTTP Client
	httpClient *http.Client
	// HTTP Client with SSRF protection, for requests to user- or remote-controlled URLs
	ssrfHTTPClient *http.Client
	// HTTP Routers
	routerMu sync.RWMutex
	d        http.Handler
	// IndexNow
	inKey  []byte
	inLoad sync.Once
	// Inits
	initLogOnce, initMarkdownOnce, initSessionStoresOnce, initCacheOnce sync.Once
	// Logs (HTTP)
	logf         *rotatelog.Writer
	logCloseOnce sync.Once
	// Logs (Program)
	logger   *slog.Logger
	logLevel *slog.LevelVar
	// Markdown
	mdParser, titleMdParser     parser.Parser
	mdRenderer, titleMdRenderer html.Renderer
	textRenderer                html.Renderer
	announcementRenderer        html.Renderer
	// Media
	mediaStorageInit          sync.Once
	mediaStorage              mediaStorage
	mediaOptimizationVariants []variantType
	mediaOptimizationSizes    string
	// Microformats
	mfInit  sync.Once
	mfCache *c.Cache[string, []byte]
	// Micropub
	mpImpl *micropubImplementation
	// Notifications
	notificationSender *router.ServiceRouter
	// Plugins
	pluginHost   *plugins.PluginHost
	pluginRoutes []plugintypes.Route
	pluginWG     sync.WaitGroup
	// Profile image
	profileImageHashString string
	profileImageHashMu     sync.Mutex
	profileImageSecret     string
	// Reactions
	reactionsInit       sync.Once
	reactionsCache      *pathLookup[reactionCounts]
	reactionsGeneration atomic.Uint64
	reactionsSettingsMu sync.Mutex
	// Regex Redirects
	regexRedirects []*regexRedirect
	// Sessions
	loginSessions, captchaSessions, webauthnSessions, oidcSessions *dbSessionStore
	// OIDC
	oidcClients map[string]*oidcClient
	// Shutdown
	shutdown shutdowner.Shutdowner
	// Template strings
	ts *ts.TemplateStrings
	// Tor
	torAddress  string
	torHostname string
	// WebAuthn
	webAuthn map[string]*webauthn.WebAuthn
}
