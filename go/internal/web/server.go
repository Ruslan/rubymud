package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/gorilla/websocket"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"

	"rubymud/go/internal/buildinfo"
	"rubymud/go/internal/colorreg"
	"rubymud/go/internal/firstrun"
	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/mapref"
	"rubymud/go/internal/rulepattern"
	"rubymud/go/internal/session"
	"rubymud/go/internal/storage"
	"rubymud/go/internal/updatecheck"
)

const restoreChunkSize = 100

//go:embed static/*
var webFiles embed.FS

type Server struct {
	httpServer                    *http.Server
	manager                       *session.Manager
	store                         *storage.Store
	upgrader                      websocket.Upgrader
	apiToken                      string
	webAuthRuntime                *webAuthRuntime
	webListener                   WebListenerConfig
	mcp                           MCPConfig
	mcpRuntime                    *mcpRuntime
	mcpSessions                   *mcpSessionStore
	mcpTokenRandom                io.Reader
	mcpSettingsUnsubscribe        func()
	webAuthSettingsUnsubscribe    func()
	desktopOpener                 DesktopOpener
	firstRunWizard                bool        // EnableFirstRunWizard; see first_run.go
	firstRunDone                  atomic.Bool // a marker exists: the wizard never comes back
	configDir                     string
	roomImagesRoot                string
	mapSetDeleteMu                sync.Mutex
	mapSetDeleteAfterLock         func() // test hook: runs while delete holds both locks
	mapSetDeleteBeforeStoreDelete func() // test hook: runs after image staging
	restoreAfterCursorHook        func(*session.Session) error
	mapRecordingTryStop           func(*session.Session) (session.MapRecordingState, bool) // test seam
	appSettingsMu                 sync.Mutex
	appSettingsAfterCommit        func(appi18n.Locale) // test seam; called under appSettingsMu
	mapperLanguageCode            atomic.Uint32
	hostGuardPort                 atomic.Pointer[string] // set by Serve; see host_guard.go
	downloadLinks                 downloadLinkStore      // one-time links for the system browser
	updates                       *updatecheck.Checker   // "a new version is out"; see SetUpdateChecker
	// wsOutboxLimit bounds each WebSocket's send queue; 0 means
	// session.DefaultOutboxLimit. Tests shrink it.
	wsOutboxLimit int
}

// MCPConfig holds command-line/environment overrides for MCP. Enabled and Token
// retain their old meanings for callers constructing MCPConfig{Enabled: true};
// the Set fields distinguish explicit false/empty command-line overrides.
type MCPConfig struct {
	Enabled    bool
	Token      string
	EnabledSet bool
	TokenSet   bool
}

// ValidateMCPConfig preserves validation for legacy callers which supply a
// complete MCPConfig directly. Explicit CLI/environment state can depend on a
// persisted digest and is reconciled after storage is loaded by New.
func ValidateMCPConfig(listenAddr string, config MCPConfig) error {
	config = config.normalized()
	if !config.Enabled {
		return nil
	}
	if config.Token != "" {
		if !validBearerToken(config.Token) {
			return errors.New("MCP token is not a valid Bearer token")
		}
		return nil
	}
	// Explicit command-line/environment enabled state is independent of token
	// ownership and may use a persisted digest, which is loaded by New.
	if config.EnabledSet {
		return nil
	}

	host, _, err := net.SplitHostPort(listenAddr)
	if err != nil {
		return fmt.Errorf("invalid HTTP listen address for tokenless MCP: %w", err)
	}
	if isLoopbackHost(host) {
		return nil
	}
	return errors.New("tokenless MCP requires an explicit loopback --listen address")
}

func validBearerToken(token string) bool {
	padding := false
	payload := false
	for i := 0; i < len(token); i++ {
		c := token[i]
		if c == '=' {
			if !payload {
				return false
			}
			padding = true
			continue
		}
		if padding {
			return false
		}
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("-._~+/", rune(c))) {
			return false
		}
		payload = true
	}
	return payload
}

func isLoopbackHost(host string) bool {
	ip := net.ParseIP(host)
	if ip != nil {
		return ip.IsLoopback()
	}
	if !strings.EqualFold(host, "localhost") {
		return false
	}
	ips, err := net.LookupIP(host)
	if err != nil || len(ips) == 0 {
		return false
	}
	for _, ip := range ips {
		if !ip.IsLoopback() {
			return false
		}
	}
	return true
}

// validateMCPListenerAddr closes the DNS/TOCTOU gap left by validating a
// configured hostname before net.Listen resolves it.
func validateMCPListenerAddr(addr net.Addr, config MCPConfig) error {
	config = config.normalized()
	if !config.Enabled || config.Token != "" {
		return nil
	}
	tcpAddr, ok := addr.(*net.TCPAddr)
	if !ok || tcpAddr.IP == nil || !tcpAddr.IP.IsLoopback() {
		return errors.New("tokenless MCP listener did not bind to a loopback address")
	}
	return nil
}

// BasicAuth holds the optional operator override for database-managed web
// access credentials. MCP has its own Bearer credential because both schemes
// cannot share one Authorization header.
type BasicAuth struct {
	User string
	Pass string
}

func (b BasicAuth) enabled() bool {
	return b.User != "" && b.Pass != ""
}

// isPublicAsset reports whether a path must stay reachable without basic auth
// so the PWA can be discovered and installed. A gated manifest or icon breaks
// install because browsers fetch them without credentials.
func isPublicAsset(path string) bool {
	switch path {
	case "/manifest.webmanifest", "/manifest.json", "/service-worker.js", "/app-icon.svg", "/favicon.ico", "/favicon.svg":
		return true
	}
	return strings.HasPrefix(path, "/assets/")
}

type clientMessage struct {
	Method          string `json:"method"`
	Value           string `json:"value"`
	Source          string `json:"source"`
	SessID          int64  `json:"sess_id"`
	ClientCommandID string `json:"client_command_id"`
}

// New preserves the package's historical constructor for in-process callers.
// The executable uses NewWithWebListenerConfig so startup can distinguish a
// saved listener from an explicit --listen operator override.
func New(listenAddr string, manager *session.Manager, store *storage.Store, configDir string, basicAuth BasicAuth, mcp MCPConfig) (*Server, error) {
	return newServer(WebListenerConfig{CurrentAddr: listenAddr, ConfiguredAddr: listenAddr}, manager, store, configDir, basicAuth, mcp)
}

// NewWithWebListenerConfig creates the production server with resolved
// current and next-start listener ownership. The final exposure check happens
// after net.Listen resolves the actual bound address in ListenAndServe.
func NewWithWebListenerConfig(listener WebListenerConfig, manager *session.Manager, store *storage.Store, configDir string, basicAuth BasicAuth, mcp MCPConfig) (*Server, error) {
	if err := ValidateWebListenAddr(listener.CurrentAddr); err != nil {
		return nil, fmt.Errorf("current web listener: %w", err)
	}
	if err := ValidateWebListenAddr(listener.ConfiguredAddr); err != nil {
		return nil, fmt.Errorf("configured web listener: %w", err)
	}
	return newServer(listener, manager, store, configDir, basicAuth, mcp)
}

func newServer(listener WebListenerConfig, manager *session.Manager, store *storage.Store, configDir string, basicAuth BasicAuth, mcp MCPConfig) (*Server, error) {
	listenAddr := listener.CurrentAddr
	persistedWebAuth, err := store.GetWebAuthSettings()
	if err != nil {
		return nil, fmt.Errorf("load web access settings: %w", err)
	}
	webAuthRuntime, err := newWebAuthRuntime(persistedWebAuth, basicAuth, listener.DesktopMode)
	if err != nil {
		return nil, fmt.Errorf("web access configuration: %w", err)
	}
	mcp = mcp.normalized()
	// Preserve the established operator-facing startup failure for the legacy
	// explicit Enabled:true form. Database-owned state is instead reconciled
	// fail-closed so the Settings UI remains available to repair it.
	if mcp.Enabled && !mcp.EnabledSet && !mcp.TokenSet && mcp.Token == "" {
		if err := ValidateMCPConfig(listenAddr, mcp); err != nil {
			return nil, err
		}
	}
	persistedMCP, err := store.GetMCPSettings()
	if err != nil {
		return nil, fmt.Errorf("load MCP settings: %w", err)
	}
	runtime, err := newMCPRuntime(listenAddr, persistedMCP, mcp)
	if err != nil {
		return nil, err
	}
	log.Printf("creating web server on %s", listenAddr)

	apiToken, _ := store.GetSetting("api_token")
	if apiToken == "" {
		tokenBytes := make([]byte, 16)
		rand.Read(tokenBytes)
		apiToken = hex.EncodeToString(tokenBytes)
		_ = store.SetSetting("api_token", apiToken)
	}

	s := &Server{
		manager:        manager,
		store:          store,
		configDir:      configDir,
		roomImagesRoot: store.RoomImagesRoot(),
		apiToken:       apiToken,
		webAuthRuntime: webAuthRuntime,
		webListener:    listener,
		mcp:            mcp,
		mcpRuntime:     runtime,
		mcpSessions:    newMCPSessionStore(),
		mcpTokenRandom: rand.Reader,
		upgrader: websocket.Upgrader{
			CheckOrigin: func(r *http.Request) bool {
				return sameOriginRequest(r)
			},
		},
	}
	s.setMapperLanguage(s.appLanguage())
	// A checker that only answers Settings and the boot data; the host
	// replaces it with the one it runs (SetUpdateChecker).
	s.SetUpdateChecker(updatecheck.New(updatecheck.Config{
		Store: store, CurrentVersion: buildinfo.Version, DefaultEnabled: listener.DesktopMode,
	}))
	s.mcpSettingsUnsubscribe = store.SubscribeMCPSettings(func(settings storage.MCPSettings) {
		_ = s.applyPersistedMCPSettings(settings)
	})
	s.webAuthSettingsUnsubscribe = store.SubscribeWebAuthSettings(func(settings storage.WebAuthSettings) {
		_ = s.webAuthRuntime.replacePersisted(settings)
	})
	// Close the read/subscribe race: a write missed before registration is seen
	// here, while revision ordering makes a concurrent callback win over stale data.
	currentMCP, err := store.GetMCPSettings()
	if err != nil {
		s.mcpSettingsUnsubscribe()
		s.webAuthSettingsUnsubscribe()
		return nil, fmt.Errorf("reload MCP settings after subscribe: %w", err)
	}
	if err := s.applyPersistedMCPSettings(currentMCP); err != nil {
		s.mcpSettingsUnsubscribe()
		s.webAuthSettingsUnsubscribe()
		return nil, err
	}
	currentWebAuth, err := store.GetWebAuthSettings()
	if err != nil {
		s.mcpSettingsUnsubscribe()
		s.webAuthSettingsUnsubscribe()
		return nil, fmt.Errorf("reload web access settings after subscribe: %w", err)
	}
	if err := s.webAuthRuntime.replacePersisted(currentWebAuth); err != nil {
		s.mcpSettingsUnsubscribe()
		s.webAuthSettingsUnsubscribe()
		return nil, err
	}
	if err := s.recoverMapSetImageTombstones(); err != nil {
		s.mcpSettingsUnsubscribe()
		s.webAuthSettingsUnsubscribe()
		return nil, fmt.Errorf("recover map-set image cleanup: %w", err)
	}

	r := chi.NewRouter()
	// First: refuse foreign Host names on a loopback listener (DNS rebinding).
	r.Use(s.hostGuardMiddleware)
	// MCP credentials belong only in Authorization. Reject any query before the
	// request logger can record a client accidentally putting a secret in the URL.
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/mcp" && r.URL.RawQuery != "" {
				if !s.mcpRuntime.snapshotValue().enabled {
					http.NotFound(w, r)
					return
				}
				http.Error(w, "MCP endpoint does not accept query parameters", http.StatusBadRequest)
				return
			}
			next.ServeHTTP(w, r)
		})
	})
	r.Use(middleware.Logger)
	r.Use(middleware.Recoverer)

	// Keep a disabled /mcp indistinguishable from any other missing route, even
	// when HTTP basic auth is enabled. The catch-all index handler must not turn
	// this into a successful HTML response.
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if (r.URL.Path == "/mcp" && !s.mcpRuntime.snapshotValue().enabled) || strings.HasPrefix(r.URL.Path, "/mcp/") {
				http.NotFound(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	})

	// HTTP basic auth is a runtime gate so Settings changes take effect without
	// rebuilding the router. PWA assets remain public; MCP uses its own Bearer
	// credential because both schemes cannot share Authorization.
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/mcp" || isPublicAsset(r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			user, pass, ok := r.BasicAuth()
			if !s.webAuthRuntime.authenticate(user, pass, ok) {
				w.Header().Set("WWW-Authenticate", `Basic realm="mudhost", charset="UTF-8"`)
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	})

	// Token protection: check X-Session-Token header
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !strings.HasPrefix(r.URL.Path, "/api") && r.URL.Path != "/ws" {
				next.ServeHTTP(w, r)
				return
			}
			token := r.Header.Get("X-Session-Token")
			if token == "" {
				token = r.URL.Query().Get("token")
			}
			if token == "" && s.downloadLinks.consume(r) {
				next.ServeHTTP(w, r)
				return
			}
			if token != s.apiToken {
				http.Error(w, "Unauthorized: Invalid or missing session token", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	})

	r.HandleFunc("/ws", s.handleWebSocket)
	r.Handle("/mcp", http.HandlerFunc(s.handleMCP))

	r.Get("/favicon.ico", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/x-icon")
		w.WriteHeader(http.StatusNoContent)
	})

	r.Get("/settings", s.handleSettingsIndex)
	r.Get("/settings/*", s.handleSettingsIndex)

	r.Route("/api", func(r chi.Router) {
		r.Post("/desktop/open", s.handleDesktopOpen)
		r.Post("/first-run", s.handleFirstRun)
		r.Route("/sessions", func(r chi.Router) {
			r.Get("/", s.listSessions)
			r.Post("/", s.createSession)
			r.Route("/{sessionID}", func(r chi.Router) {
				r.Put("/", s.updateSession)
				r.Delete("/", s.deleteSession)
				r.Post("/connect", s.connectSession)
				r.Post("/disconnect", s.disconnectSession)

				r.Route("/variables", func(r chi.Router) {
					r.Get("/", s.listVariables)
					r.Get("/resolved", s.listResolvedVariables)
					r.Post("/", s.setVariable)
					r.Delete("/{key}", s.deleteVariable)
				})

				r.Route("/history", func(r chi.Router) {
					r.Get("/", s.listHistory)
					r.Delete("/{entryID}", s.deleteHistoryEntry)
				})

				r.Route("/logs", func(r chi.Router) {
					r.Get("/", s.listLogs)
					r.Get("/live", s.listLiveLogs)
					r.Get("/search", s.listSearch)
					r.Get("/{entryID}/context", s.getLogContext)
					r.Get("/download", s.downloadLogs)
					r.Get("/export-html", s.exportLogHTML)
				})

				r.Route("/profiles", func(r chi.Router) {
					r.Get("/", s.listSessionProfiles)
					r.Post("/", s.addProfileToSession)
					r.Put("/reorder", s.reorderSessionProfiles)
					r.Delete("/{profileID}", s.removeProfileFromSession)
				})

				r.Route("/groups", func(r chi.Router) {
					r.Get("/", s.listSessionGroups)
					r.Post("/{name}/toggle", s.toggleSessionGroup)
				})

				r.Get("/hotkeys", s.listSessionHotkeys)

				// Mapper: which map set this session uses, and manual re-anchor.
				r.Get("/active-map-set", s.getActiveMapSet)
				r.Post("/active-map-set", s.setActiveMapSet)
				r.Post("/map-anchor", s.anchorMapPosition)
				r.Post("/map-path", s.mapPath)
				r.Post("/map-walk", s.mapWalk)
				r.Post("/map-walk/cancel", s.cancelMapWalk)
				r.Post("/map-walk/resume", s.resumeMapWalk)
				r.Post("/map-cell-patch", s.mapCellPatch)
				r.Post("/map-cell-dt", s.mapCellDT)
				r.Get("/map-cell-knowledge", s.getMapCellKnowledge)
				r.Patch("/map-cell-knowledge", s.patchMapCellKnowledge)
				r.Get("/map-bookmarks", s.listMapBookmarks)
				r.Post("/map-bookmark", s.setMapBookmark)
				r.Post("/map-dt-allow", s.mapDTAllow)
				r.Post("/map-room-delete-leaf", s.mapDeleteLeafRoom)
				r.Post("/map-room-delete", s.mapDeleteRoom)
				r.Post("/map-room-add", s.mapAddRoom)
				r.Post("/map-rooms-shift", s.mapShiftRooms)
				r.Get("/map-live-room", s.mapLiveRoom)
				r.Post("/map-record-room", s.mapRecordRoom)
				r.Get("/map-recording-state", s.mapRecordingState)
				r.Post("/map-recording-start", s.mapRecordingStart)
				r.Post("/map-recording-stop", s.mapRecordingStop)
				r.Post("/map-reconciliation/preview", s.mapReconciliationPreview)
				r.Post("/map-reconciliation/apply", s.mapReconciliationApply)
				r.Post("/map-reconciliation/accept-mutable-exits", s.mapReconciliationAcceptMutableExits)
				r.Post("/map-mark-edge", s.mapMarkEdge)
				r.Post("/map-edge-attrs", s.mapEdgeAttrs)
				r.Post("/map-portals", s.mapPortal)
				r.Patch("/map-portals", s.mapPortal)
				r.Delete("/map-portals", s.mapPortal)
				r.Post("/map-zones/preview", s.mapZoneMove)
				r.Post("/map-zones/apply", s.mapZoneMove)
				r.Post("/map-zones/rename", s.mapZoneMove)
				r.Post("/map-zones/rename/preview", s.mapZoneMove)
				r.Post("/map-zones/rename/apply", s.mapZoneMove)
				r.Post("/map-undo", s.mapUndo)

				// Which ROOM FORMAT (mapper profile) this session parses with.
				// Unrelated to /sessions/{id}/profiles above (alias/trigger layering).
				r.Get("/mapper-profile", s.getSessionMapperProfile)
				r.Post("/mapper-profile", s.setSessionMapperProfile)
			})
		})

		r.Route("/profiles", func(r chi.Router) {
			r.Get("/", s.listProfiles)
			r.Post("/", s.createProfile)
			r.Post("/export/all", s.exportAllProfilesToFiles)
			r.Post("/import/all", s.importAllProfilesFromFiles)
			r.Post("/import", s.importProfileFromFile)
			r.Get("/files", s.listProfileFiles)

			r.Route("/{profileID}", func(r chi.Router) {
				r.Post("/export", s.exportProfileToFile)
				r.Put("/", s.updateProfile)
				r.Delete("/", s.deleteProfile)

				r.Route("/aliases", func(r chi.Router) {
					r.Get("/", s.listProfileAliases)
					r.Post("/", s.createProfileAlias)
					r.Route("/{id}", func(r chi.Router) {
						r.Put("/", s.updateProfileAlias)
						r.Delete("/", s.deleteProfileAlias)
					})
				})
				r.Route("/variables", func(r chi.Router) {
					r.Get("/", s.listProfileVariables)
					r.Post("/", s.createProfileVariable)
					r.Route("/{id}", func(r chi.Router) {
						r.Put("/", s.updateProfileVariable)
						r.Delete("/", s.deleteProfileVariable)
					})
				})
				r.Route("/triggers", func(r chi.Router) {
					r.Get("/", s.listProfileTriggers)
					r.Post("/", s.createProfileTrigger)
					r.Route("/{id}", func(r chi.Router) {
						r.Put("/", s.updateProfileTrigger)
						r.Delete("/", s.deleteProfileTrigger)
					})
				})
				r.Route("/highlights", func(r chi.Router) {
					r.Get("/", s.listProfileHighlights)
					r.Post("/", s.createProfileHighlight)
					r.Route("/{id}", func(r chi.Router) {
						r.Put("/", s.updateProfileHighlight)
						r.Delete("/", s.deleteProfileHighlight)
					})
				})
				r.Route("/subs", func(r chi.Router) {
					r.Get("/", s.listProfileSubs)
					r.Post("/", s.createProfileSub)
					r.Route("/{id}", func(r chi.Router) {
						r.Put("/", s.updateProfileSub)
						r.Delete("/", s.deleteProfileSub)
					})
				})
				r.Route("/hotkeys", func(r chi.Router) {
					r.Get("/", s.listProfileHotkeys)
					r.Post("/", s.createProfileHotkey)
					r.Route("/{id}", func(r chi.Router) {
						r.Put("/", s.updateProfileHotkey)
						r.Delete("/", s.deleteProfileHotkey)
					})
				})
				r.Route("/timers", func(r chi.Router) {
					r.Get("/", s.listProfileTimers)
					r.Post("/", s.createOrUpdateProfileTimer)
					r.Delete("/{name}", s.deleteProfileTimer)
					r.Post("/{name}/subscriptions", s.createOrUpdateProfileTimerSubscription)
					r.Delete("/{name}/subscriptions/{second}/{sortOrder}", s.deleteProfileTimerSubscription)
				})
				r.Route("/groups", func(r chi.Router) {
					r.Get("/", s.listProfileGroups)
					r.Post("/toggle", s.toggleProfileGroup)
				})
			})
		})

		r.Get("/colors", s.listColors)
		r.Post("/patterns/preview", s.previewPattern)

		r.Route("/map-sets", func(r chi.Router) {
			r.Get("/", s.listMapSets)
			r.Post("/", s.createEmptyMapSet)
			r.Post("/import", s.importMapSet)
			r.Get("/{id}/zones", s.listMapSetZones)
			r.Get("/{id}/rooms/search", s.searchMapRooms)
			r.Get("/{id}/death-traps", s.listMapDeathTraps)
			r.Get("/{id}/knowledge", s.listMapZoneKnowledge)
			r.Get("/{id}/inhabitants", s.listRoomInhabitants)
			r.Get("/{id}/inhabitants/catalog", s.listInhabitantCatalog)
			r.Post("/{id}/inhabitants", s.createRoomInhabitant)
			r.Patch("/{id}/inhabitants/{inhabitantID}", s.updateRoomInhabitant)
			r.Delete("/{id}/inhabitants/{inhabitantID}", s.deleteRoomInhabitant)
			r.Delete("/{id}", s.deleteMapSet)
		})
		r.Get("/rooms", s.listRooms)

		// Room-format profiles. NOTE the name: these describe how to PARSE a room
		// block, and have nothing to do with /api/profiles (alias/trigger layering).
		r.Route("/mapper-profiles", func(r chi.Router) {
			r.Get("/", s.listMapperProfiles)
			r.Post("/", s.createMapperProfile)
			// Literal actions are registered before /{id} so chi cannot route them as ids.
			r.Post("/validate", s.validateMapperProfileSpec)
			r.Post("/replay", s.replayMapperProfileSpec)
			r.Put("/{id}", s.updateMapperProfile)
			r.Delete("/{id}", s.deleteMapperProfile)
		})

		r.Route("/app", func(r chi.Router) {
			r.Get("/settings", s.getAppSettings)
			r.Put("/settings", s.updateAppSettings)
			r.Post("/settings/rotate-api-token", s.rotateAPIToken)
			r.Get("/update", s.getUpdateStatus)
			r.Post("/update/check", s.checkForUpdate)
			r.Post("/update/dismiss", s.dismissUpdate)
		})
		r.Route("/mcp", func(r chi.Router) {
			r.Get("/settings", s.getMCPSettings)
			r.Post("/settings", s.updateMCPSettings)
			r.Patch("/settings", s.updateMCPSettings)
			r.Post("/settings/token", s.rotateMCPToken)
		})
		r.Route("/web-auth", func(r chi.Router) {
			r.Get("/settings", s.getWebAuthSettings)
			r.Patch("/settings", s.updateWebAuthSettings)
		})
	})

	r.Handle("/*", http.HandlerFunc(s.handleIndex))

	s.httpServer = &http.Server{
		Addr:    listenAddr,
		Handler: r,
	}
	s.httpServer.RegisterOnShutdown(func() {
		s.mcpSettingsUnsubscribe()
		s.webAuthSettingsUnsubscribe()
		s.mcpSessions.clear()
	})

	return s, nil
}

func (s *Server) ListenAndServe() error {
	listener, err := net.Listen("tcp", s.httpServer.Addr)
	if err != nil {
		return err
	}
	return s.Serve(listener)
}

// Serve runs the server on an already bound listener (the desktop app binds
// its persisted loopback port itself). The exposure checks run against the
// listener's real address exactly as for ListenAndServe, and the listener is
// closed when they refuse it.
func (s *Server) Serve(listener net.Listener) error {
	if err := validateWebAuthListenerAddr(listener.Addr(), s.webAuthRuntime.status().EffectiveEnabled); err != nil {
		_ = listener.Close()
		return err
	}
	gate := s.mcpRuntime.snapshotValue()
	listenerConfig := MCPConfig{Enabled: gate.enabled}
	if gate.hasToken {
		listenerConfig.Token = "configured"
	}
	if err := validateMCPListenerAddr(listener.Addr(), listenerConfig); err != nil {
		_ = listener.Close()
		return err
	}
	s.setHostGuard(listener.Addr())
	err := s.httpServer.Serve(listener)
	s.mcpSettingsUnsubscribe()
	s.webAuthSettingsUnsubscribe()
	s.mcpSessions.clear()
	return err
}

// Shutdown stops accepting connections and waits for in-flight HTTP requests
// until ctx ends. Hijacked WebSocket connections are not waited for; their
// game sessions are closed by the session manager.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.httpServer.Shutdown(ctx)
}

// Close releases ephemeral MCP continuity state along with the HTTP listener.
func (s *Server) Close() error {
	s.mcpSettingsUnsubscribe()
	s.webAuthSettingsUnsubscribe()
	s.mcpSessions.clear()
	return s.httpServer.Close()
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if path == "/" {
		path = "index.html"
	} else {
		path = strings.TrimPrefix(path, "/")
	}

	content, err := webFiles.ReadFile("static/" + path)
	if err != nil {
		content, err = webFiles.ReadFile("static/index.html")
		if err != nil {
			http.Error(w, "failed to load web assets", http.StatusInternalServerError)
			return
		}
		path = "index.html"
	}

	if strings.HasSuffix(path, ".html") {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		html := s.injectAppBoot(string(content))
		w.Write([]byte(html))
		return
	}
	http.ServeContent(w, r, path, time.Now(), strings.NewReader(string(content)))
}

func (s *Server) handleSettingsIndex(w http.ResponseWriter, r *http.Request) {
	content, err := webFiles.ReadFile("static/settings.html")
	if err != nil {
		http.Error(w, "failed to load web assets", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	html := s.injectAppBoot(string(content))
	w.Write([]byte(html))
}

// appLanguageSetting is the stored interface-language choice: auto, en or ru.
func (s *Server) appLanguageSetting() string {
	value, err := s.store.GetSetting(appi18n.LanguageSettingKey)
	if err != nil {
		return appi18n.NormalizeLanguageSetting("")
	}
	return appi18n.NormalizeLanguageSetting(value)
}

// appLanguage is the effective interface locale: the stored choice, with
// auto resolved to the system locale detected at startup.
func (s *Server) appLanguage() appi18n.Locale {
	return appi18n.ResolveLanguage(s.appLanguageSetting())
}

// mapperLanguage is the request-hot locale snapshot. Mapper route/status calls
// must not hit SQLite merely to serialize authored UI copy.
func (s *Server) mapperLanguage() appi18n.Locale {
	if s.mapperLanguageCode.Load() == 1 {
		return appi18n.Russian
	}
	return appi18n.English
}

func (s *Server) setMapperLanguage(locale appi18n.Locale) {
	if locale == appi18n.Russian {
		s.mapperLanguageCode.Store(1)
		return
	}
	s.mapperLanguageCode.Store(0)
}

// FirstRunHintSetting is an app setting holding a short key hint for new
// users as {"en": ..., "ru": ...}; a first-run preset saves it. The page gets
// it in the app language (English fallback).
const FirstRunHintSetting = firstrun.HintSetting

// FirstRunKeyMapSetting optionally names a picture of the hinted keys, as a
// path on this server (e.g. /rmud-keys-mac.svg, a UI asset); the hint links
// to it. Anything but a same-origin path is ignored.
const FirstRunKeyMapSetting = firstrun.KeyMapSetting

func (s *Server) injectAppBoot(html string) string {
	locale := s.appLanguage()
	hint, keyMap := "", ""
	// The hint describes the desktop app's keys; a database carried to
	// mudhost keeps the setting, but a browser page must not show it.
	if s.webListener.DesktopMode {
		hint = s.firstRunHint(locale)
	}
	if hint != "" {
		keyMap = s.firstRunKeyMap()
	}
	return injectAppBoot(html, s.apiToken, locale, s.webListener.DesktopMode, hint, keyMap, s.firstRunWizardPending(), s.updates.Notice())
}

func (s *Server) firstRunKeyMap() string {
	path, err := s.store.GetSetting(FirstRunKeyMapSetting)
	if err != nil || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "\\:") || hasControlChar(path) {
		return ""
	}
	return path
}

func (s *Server) firstRunHint(locale appi18n.Locale) string {
	raw, err := s.store.GetSetting(FirstRunHintSetting)
	if err != nil || raw == "" {
		return ""
	}
	var texts map[string]string
	if json.Unmarshal([]byte(raw), &texts) != nil {
		return ""
	}
	if text := texts[string(locale)]; text != "" {
		return text
	}
	return texts[string(appi18n.English)]
}

func injectAppBoot(html, apiToken string, locale appi18n.Locale, desktop bool, firstRunHint, firstRunKeyMap string, firstRunWizard bool, update *updatecheck.Notice) string {
	tokenJSON, _ := json.Marshal(apiToken)
	localeJSON, _ := json.Marshal(string(locale))
	boot := "<script>window.API_TOKEN=" + string(tokenJSON) + ";window.APP_LANGUAGE=" + string(localeJSON)
	if desktop {
		// The desktop WebView ignores window.open/_blank; the UI routes them
		// through POST /api/desktop/open instead (ui/src/desktopOpen.ts).
		boot += ";window.APP_DESKTOP=true"
	}
	if firstRunHint != "" {
		// json.Marshal escapes <, > and & so the text cannot close the script.
		hintJSON, _ := json.Marshal(firstRunHint)
		boot += ";window.APP_FIRST_RUN_HINT=" + string(hintJSON)
	}
	if firstRunKeyMap != "" {
		keyMapJSON, _ := json.Marshal(firstRunKeyMap)
		boot += ";window.APP_FIRST_RUN_KEY_MAP=" + string(keyMapJSON)
	}
	if firstRunWizard {
		// A fresh database: the page shows the first-run wizard
		// (ui/src/firstRunWizard.ts, POST /api/first-run). It starts in the
		// system language and keeps "auto" when the player leaves it there.
		systemJSON, _ := json.Marshal(string(appi18n.SystemLocale()))
		boot += ";window.APP_FIRST_RUN_WIZARD=true;window.APP_SYSTEM_LANGUAGE=" + string(systemJSON)
	}
	if update != nil {
		// A newer release the user has not hidden (src/updateNotice.ts).
		updateJSON, _ := json.Marshal(session.UpdateNotice{Version: update.Version, URL: update.URL})
		boot += ";window.APP_UPDATE=" + string(updateJSON)
	}
	boot += "</script>"
	html = strings.Replace(html, "<!-- %TOKEN% -->", boot, 1)
	return strings.Replace(html, `<html lang="en">`, `<html lang="`+string(locale)+`">`, 1)
}

func sameOriginRequest(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	originURL, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if !strings.EqualFold(originURL.Host, r.Host) {
		return false
	}
	requestScheme := forwardedScheme(r)
	if requestScheme == "" {
		return true
	}
	return strings.EqualFold(originURL.Scheme, requestScheme)
}

func forwardedScheme(r *http.Request) string {
	if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
		return strings.TrimSpace(strings.Split(proto, ",")[0])
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

func (s *Server) getSession(r *http.Request) (*session.Session, int64, error) {
	idStr := chi.URLParam(r, "sessionID")
	if idStr == "" {
		return nil, 0, nil
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return nil, 0, err
	}
	sess, _ := s.manager.GetSession(id)
	return sess, id, nil
}

func (s *Server) getProfileID(r *http.Request) (int64, error) {
	idStr := chi.URLParam(r, "profileID")
	if idStr == "" {
		return 0, nil
	}
	return strconv.ParseInt(idStr, 10, 64)
}

func (s *Server) notifyProfileChanged(profileID int64, domain string) {
	sessionIDs, _ := s.store.GetSessionIDsForProfile(profileID)
	for _, id := range sessionIDs {
		if sess, ok := s.manager.GetSession(id); ok {
			sess.NotifySettingsChanged(domain)
		}
	}
}

// App Settings

type appSettingsJSON struct {
	APIToken             string `json:"api_token"`
	AllowExecCommand     bool   `json:"allow_exec_command"`
	AllowWebFetchCommand bool   `json:"allow_webfetch_command"`
	// Language is the stored choice (auto, en or ru); LanguageEffective
	// is the locale it resolves to and LanguageSystem what auto resolves to.
	Language          string `json:"language"`
	LanguageEffective string `json:"language_effective"`
	LanguageSystem    string `json:"language_system"`
	CheckUpdates      bool   `json:"check_updates"`
}

type appSettingsUpdateJSON struct {
	AllowExecCommand     *bool   `json:"allow_exec_command"`
	AllowWebFetchCommand *bool   `json:"allow_webfetch_command"`
	Language             *string `json:"language"`
	CheckUpdates         *bool   `json:"check_updates"`
}

type mcpSettingsJSON struct {
	Enabled                  bool   `json:"enabled"`
	RequestedEnabled         bool   `json:"requested_enabled"`
	EffectiveEnabled         bool   `json:"effective_enabled"`
	TokenConfigured          bool   `json:"token_configured"`
	ExternallyManaged        bool   `json:"externally_managed"`
	ExternallyManagedReason  string `json:"externally_managed_reason,omitempty"`
	EnabledExternallyManaged bool   `json:"enabled_externally_managed"`
	TokenExternallyManaged   bool   `json:"token_externally_managed"`
	ListenerExposure         string `json:"listener_exposure"`
	Token                    string `json:"token,omitempty"`
}

type mcpSettingsUpdateJSON struct {
	Enabled *bool `json:"enabled"`
}

type webAuthSettingsJSON struct {
	Enabled                   bool   `json:"enabled"`
	RequestedEnabled          bool   `json:"requested_enabled"`
	EffectiveEnabled          bool   `json:"effective_enabled"`
	Username                  string `json:"username"`
	CredentialConfigured      bool   `json:"credential_configured"`
	ExternallyManaged         bool   `json:"externally_managed"`
	ExternallyManagedReason   string `json:"externally_managed_reason,omitempty"`
	CurrentListener           string `json:"current_listener"`
	CurrentExposure           string `json:"current_exposure"`
	ConfiguredListener        string `json:"configured_listener"`
	ConfiguredExposure        string `json:"configured_exposure"`
	ListenerExternallyManaged bool   `json:"listener_externally_managed"`
	RestartRequired           bool   `json:"restart_required"`
	// DesktopMode: this is the desktop app, which is local-only; Web Access
	// cannot be changed here and DesktopModeReason says why (localized).
	DesktopMode       bool   `json:"desktop_mode"`
	DesktopModeReason string `json:"desktop_mode_reason,omitempty"`
}

type webAuthSettingsUpdateJSON struct {
	Enabled    *bool   `json:"enabled"`
	Username   *string `json:"username"`
	Password   *string `json:"password"`
	ListenAddr *string `json:"listen_addr"`
}

const webAuthAdminBodyLimit = 4096

func (s *Server) getWebAuthSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.webAuthSettingsStatus())
}

func (s *Server) webAuthSettingsStatus() webAuthSettingsJSON {
	status := s.webAuthRuntime.status()
	persisted := s.webAuthRuntime.persistedValue()
	configured := persisted.ListenAddr
	if configured == "" {
		configured = DefaultWebListenAddr
	}
	status.CurrentListener = s.webListener.CurrentAddr
	status.CurrentExposure = WebListenerExposure(s.webListener.CurrentAddr)
	status.ConfiguredListener = configured
	status.ConfiguredExposure = WebListenerExposure(configured)
	status.ListenerExternallyManaged = s.webListener.ExternallyManaged
	status.RestartRequired = status.CurrentListener != status.ConfiguredListener
	if s.webListener.DesktopMode {
		status.DesktopMode = true
		status.DesktopModeReason = appi18n.Message(s.appLanguage(), appi18n.WebAuthDesktopLocalOnly, nil)
		// The saved listener only applies to a mudhost start; this process
		// never moves off its loopback port.
		status.RestartRequired = false
	}
	return status
}

func decodeWebAuthSettingsUpdate(w http.ResponseWriter, r *http.Request, update *webAuthSettingsUpdateJSON) (int, error) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return http.StatusUnsupportedMediaType, errors.New("Content-Type must be application/json")
	}
	r.Body = http.MaxBytesReader(w, r.Body, webAuthAdminBodyLimit)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(update); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return http.StatusRequestEntityTooLarge, errors.New("request body is too large")
		}
		return http.StatusBadRequest, errors.New("invalid web access settings payload")
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return http.StatusRequestEntityTooLarge, errors.New("request body is too large")
		}
		return http.StatusBadRequest, errors.New("request body must contain one JSON object")
	}
	if update.Enabled == nil {
		return http.StatusBadRequest, errors.New("enabled is required")
	}
	if (update.Username == nil) != (update.Password == nil) {
		return http.StatusBadRequest, errors.New("username and password must be provided together")
	}
	return 0, nil
}

func validateWebAuthCredentials(username, password string) error {
	if username == "" || username != strings.TrimSpace(username) {
		return errors.New("username must not be empty or have surrounding whitespace")
	}
	if len(username) > 128 {
		return errors.New("username must be at most 128 bytes")
	}
	if strings.ContainsRune(username, ':') || strings.ContainsAny(username, "\r\n\x00") {
		return errors.New("username contains unsupported characters")
	}
	if len(password) < 12 {
		return errors.New("password must be at least 12 bytes")
	}
	if len(password) > 72 {
		return errors.New("password must be at most 72 bytes")
	}
	return nil
}

func (s *Server) updateWebAuthSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !validateMCPAdminOrigin(r) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if s.webListener.DesktopMode {
		// The desktop window cannot answer a Basic Auth challenge and the app
		// never opens a network listener, so nothing here may be changed;
		// the saved settings are left for the mudhost build.
		http.Error(w, appi18n.Message(s.appLanguage(), appi18n.WebAuthDesktopLocalOnly, nil), http.StatusConflict)
		return
	}
	var update webAuthSettingsUpdateJSON
	if status, err := decodeWebAuthSettingsUpdate(w, r, &update); err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	next := s.webAuthRuntime.persistedValue()
	credentialsExternallyManaged := s.webAuthRuntime.status().ExternallyManaged
	// Environment credentials own only the browser gate. They deliberately do
	// not prevent an operator from repairing the persisted next-start listener.
	if credentialsExternallyManaged && (update.ListenAddr == nil || update.Username != nil || *update.Enabled != next.Enabled) {
		http.Error(w, "web access credentials are managed by startup configuration", http.StatusConflict)
		return
	}
	if update.ListenAddr != nil {
		next.ListenAddr = strings.TrimSpace(*update.ListenAddr)
		if err := ValidateWebListenAddr(next.ListenAddr); err != nil {
			http.Error(w, "invalid web listener: "+err.Error(), http.StatusBadRequest)
			return
		}
	}
	if update.Username != nil {
		if err := validateWebAuthCredentials(*update.Username, *update.Password); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(*update.Password), bcrypt.DefaultCost)
		if err != nil {
			http.Error(w, "could not secure web access password", http.StatusInternalServerError)
			return
		}
		next.Username = *update.Username
		next.PasswordHash = string(hash)
	}
	if *update.Enabled && (next.Username == "" || next.PasswordHash == "") {
		http.Error(w, "username and password are required before enabling web access protection", http.StatusBadRequest)
		return
	}
	if *update.Enabled && !validWebAuthPasswordHash(next.PasswordHash) {
		http.Error(w, "saved password is invalid; provide a new username and password", http.StatusBadRequest)
		return
	}
	// Disabling must not leave either the currently bound address or the
	// saved next-start address open to the network. Change the listener to
	// local-only, restart, then remove credentials.
	configuredAddr := next.ListenAddr
	if configuredAddr == "" {
		configuredAddr = DefaultWebListenAddr
	}
	effectiveWebAccess := *update.Enabled || credentialsExternallyManaged
	if !effectiveWebAccess && (!webListenerIsLoopback(s.webListener.CurrentAddr) || !webListenerIsLoopback(configuredAddr)) {
		http.Error(w, "move both the current and next-start listener to loopback before disabling web access protection", http.StatusConflict)
		return
	}
	next.Enabled = *update.Enabled
	if _, err := s.store.SaveWebAuthSettings(next); err != nil {
		http.Error(w, "could not save web access settings", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.webAuthSettingsStatus())
}

func (s *Server) getMCPSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.mcpRuntime.status())
}

func newMCPToken(random io.Reader) (string, error) {
	bytes := make([]byte, 32)
	if _, err := io.ReadFull(random, bytes); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(bytes), nil
}

func (s *Server) generateMCPToken(excludedDigest string) (string, error) {
	for range 4 {
		token, err := newMCPToken(s.mcpTokenRandom)
		if err != nil {
			return "", err
		}
		if mcpDigest(token) != excludedDigest {
			return token, nil
		}
	}
	return "", errors.New("could not generate a distinct MCP credential")
}

func mcpDigest(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

func (s *Server) applyPersistedMCPSettings(settings storage.MCPSettings) error {
	changed, err := s.mcpRuntime.replacePersisted(settings)
	if err != nil {
		return err
	}
	if changed {
		s.mcpSessions.invalidate()
	}
	return nil
}

const mcpAdminBodyLimit = 4096

func validateMCPAdminOrigin(r *http.Request) bool {
	values := r.Header.Values("Origin")
	return len(values) == 0 || (len(values) == 1 && sameOriginRequest(r))
}

func decodeMCPSettingsUpdate(w http.ResponseWriter, r *http.Request, update *mcpSettingsUpdateJSON) (int, error) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return http.StatusUnsupportedMediaType, errors.New("Content-Type must be application/json")
	}
	r.Body = http.MaxBytesReader(w, r.Body, mcpAdminBodyLimit)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(update); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return http.StatusRequestEntityTooLarge, errors.New("request body is too large")
		}
		return http.StatusBadRequest, errors.New("invalid MCP settings payload")
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return http.StatusRequestEntityTooLarge, errors.New("request body is too large")
		}
		return http.StatusBadRequest, errors.New("request body must contain one JSON object")
	}
	if update.Enabled == nil {
		return http.StatusBadRequest, errors.New("enabled is required")
	}
	return 0, nil
}

func (s *Server) updateMCPSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !validateMCPAdminOrigin(r) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	var update mcpSettingsUpdateJSON
	if status, err := decodeMCPSettingsUpdate(w, r, &update); err != nil {
		http.Error(w, err.Error(), status)
		return
	}
	if s.mcpRuntime.enabledExternallyManaged() {
		http.Error(w, "MCP enabled state is managed by startup configuration", http.StatusConflict)
		return
	}
	status := s.mcpRuntime.status()
	if *update.Enabled && !status.TokenConfigured && status.ListenerExposure != "loopback" && s.mcpRuntime.tokenExternallyManaged() {
		http.Error(w, "MCP credential is managed by startup configuration and is required for this listener", http.StatusConflict)
		return
	}

	oneTimeToken := ""
	candidateDigest := ""
	if *update.Enabled && !status.TokenConfigured && status.ListenerExposure != "loopback" {
		var err error
		oneTimeToken, err = s.generateMCPToken("")
		if err != nil {
			http.Error(w, "could not generate MCP credential", http.StatusInternalServerError)
			return
		}
		candidateDigest = mcpDigest(oneTimeToken)
	}
	_, candidateUsed, err := s.store.UpdateMCPEnabled(*update.Enabled, candidateDigest)
	if err != nil {
		http.Error(w, "could not save MCP settings", http.StatusInternalServerError)
		return
	}
	if !candidateUsed {
		oneTimeToken = ""
	}
	response := s.mcpRuntime.status()
	response.Token = oneTimeToken
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}

func (s *Server) rotateMCPToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !validateMCPAdminOrigin(r) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1)
	if body, err := io.ReadAll(r.Body); err != nil || len(body) != 0 {
		http.Error(w, "request body must be empty", http.StatusBadRequest)
		return
	}
	if s.mcpRuntime.tokenExternallyManaged() {
		http.Error(w, "MCP credential is managed by startup configuration", http.StatusConflict)
		return
	}
	persistedBefore := s.mcpRuntime.persistedValue()
	token, err := s.generateMCPToken(persistedBefore.TokenDigest)
	if err != nil {
		http.Error(w, "could not generate MCP credential", http.StatusInternalServerError)
		return
	}
	_, err = s.store.RotateMCPTokenDigest(mcpDigest(token))
	if err != nil {
		http.Error(w, "could not save MCP settings", http.StatusInternalServerError)
		return
	}
	response := s.mcpRuntime.status()
	response.Token = token
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(response)
}

func parseSettingBool(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func boolSettingValue(value bool) string {
	if value {
		return "true"
	}
	return "false"
}

func (s *Server) appSettingsPayload() appSettingsJSON {
	apiToken, _ := s.store.GetSetting("api_token")
	allowExec, _ := s.store.GetSetting("allow_exec_command")
	allowWebFetch, _ := s.store.GetSetting("allow_webfetch_command")
	language := s.appLanguageSetting()
	return appSettingsJSON{
		APIToken:             apiToken,
		AllowExecCommand:     parseSettingBool(allowExec),
		AllowWebFetchCommand: parseSettingBool(allowWebFetch),
		Language:             language,
		LanguageEffective:    string(appi18n.ResolveLanguage(language)),
		LanguageSystem:       string(appi18n.SystemLocale()),
		CheckUpdates:         s.updates.Enabled(),
	}
}

func (s *Server) getAppSettings(w http.ResponseWriter, r *http.Request) {
	s.appSettingsMu.Lock()
	payload := s.appSettingsPayload()
	s.appSettingsMu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(payload)
}

func (s *Server) updateAppSettings(w http.ResponseWriter, r *http.Request) {
	var payload appSettingsUpdateJSON
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var language string
	if payload.Language != nil {
		var ok bool
		language, ok = appi18n.ParseLanguageSetting(*payload.Language)
		if !ok {
			http.Error(w, "language must be auto, en or ru", http.StatusBadRequest)
			return
		}
	}
	s.appSettingsMu.Lock()
	defer s.appSettingsMu.Unlock()
	previousLanguage := s.mapperLanguage()
	updates := make(map[string]string, 4)
	if payload.AllowExecCommand != nil {
		updates["allow_exec_command"] = boolSettingValue(*payload.AllowExecCommand)
	}
	if payload.AllowWebFetchCommand != nil {
		updates["allow_webfetch_command"] = boolSettingValue(*payload.AllowWebFetchCommand)
	}
	if payload.Language != nil {
		updates[appi18n.LanguageSettingKey] = language
	}
	if payload.CheckUpdates != nil {
		updates[updatecheck.SettingEnabled] = boolSettingValue(*payload.CheckUpdates)
	}
	if err := s.store.SetSettings(updates); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if payload.CheckUpdates != nil {
		s.updates.EnabledChanged()
	}
	if payload.Language != nil {
		// Auto may resolve to the locale already in use: then nothing
		// changes for open pages and nothing is broadcast.
		effective := appi18n.ResolveLanguage(language)
		if s.appSettingsAfterCommit != nil {
			s.appSettingsAfterCommit(effective)
		}
		s.setMapperLanguage(effective)
		if effective != previousLanguage {
			s.manager.BroadcastAppLanguageChanged(string(effective))
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s.appSettingsPayload())
}

// SetUpdateChecker installs the host's update checker: Settings → App and the
// boot data read it, and its notices reach every open tab.
func (s *Server) SetUpdateChecker(checker *updatecheck.Checker) {
	s.updates = checker
	checker.OnNotice(func(notice *updatecheck.Notice) {
		if notice == nil {
			s.manager.BroadcastUpdateNotice(nil)
			return
		}
		s.manager.BroadcastUpdateNotice(&session.UpdateNotice{Version: notice.Version, URL: notice.URL})
	})
}

func (s *Server) writeUpdateStatus(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.updates.Status())
}

func (s *Server) getUpdateStatus(w http.ResponseWriter, r *http.Request) {
	s.writeUpdateStatus(w)
}

// checkForUpdate is Settings' "Check now" ({"only_if_due": true} when the
// user has just turned the check on: ask only if the daily check is due). A
// failed check is not an HTTP error: the status says last_check_failed.
func (s *Server) checkForUpdate(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		OnlyIfDue bool `json:"only_if_due"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	if err := s.updates.Check(r.Context(), payload.OnlyIfDue); errors.Is(err, updatecheck.ErrDisabled) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	s.writeUpdateStatus(w)
}

// dismissUpdate hides one release's notice (the × in the main window).
func (s *Server) dismissUpdate(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Version string `json:"version"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if _, ok := updatecheck.ParseRelease(payload.Version); !ok {
		http.Error(w, "version must be a release tag such as v1.2.3", http.StatusBadRequest)
		return
	}
	if err := s.updates.Dismiss(payload.Version); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.writeUpdateStatus(w)
}

func (s *Server) rotateAPIToken(w http.ResponseWriter, r *http.Request) {
	tokenBytes := make([]byte, 16)
	rand.Read(tokenBytes)
	apiToken := hex.EncodeToString(tokenBytes)
	if err := s.store.SetSetting("api_token", apiToken); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.apiToken = apiToken
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s.appSettingsPayload())
}

// Colors

func (s *Server) listColors(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(colorreg.All())
}

// Session Variables

func (s *Server) listVariables(w http.ResponseWriter, r *http.Request) {
	_, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	vars, err := s.store.ListVariables(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	result := make([]session.VariableJSON, 0, len(vars))
	for _, v := range vars {
		result = append(result, session.VariableJSON{Key: v.Key, Value: v.Value})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

func (s *Server) setVariable(w http.ResponseWriter, r *http.Request) {
	sess, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var v struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	v.Key = strings.TrimSpace(v.Key)
	if err := s.store.SetVariable(id, v.Key, v.Value); err != nil {
		if errors.Is(err, storage.ErrInvalidVariableName) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if sess != nil {
		sess.NotifySettingsChanged("variables")
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteVariable(w http.ResponseWriter, r *http.Request) {
	sess, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	key, err := url.PathUnescape(chi.URLParam(r, "key"))
	if err != nil {
		http.Error(w, "invalid key", http.StatusBadRequest)
		return
	}
	if key == "" {
		http.Error(w, "missing key", http.StatusBadRequest)
		return
	}
	if err := s.store.DeleteVariable(id, key); err != nil {
		if errors.Is(err, storage.ErrVariableNotFound) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if sess != nil {
		sess.NotifySettingsChanged("variables")
	}
	w.WriteHeader(http.StatusNoContent)
}

// Session History

type historyListResponse struct {
	Entries      []storage.HistoryEntry `json:"entries"`
	HasMore      bool                   `json:"has_more"`
	NextBeforeID *int64                 `json:"next_before_id,omitempty"`
}

func (s *Server) listHistory(w http.ResponseWriter, r *http.Request) {
	_, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	query := r.URL.Query()
	limit := 1000
	if limitStr := query.Get("limit"); limitStr != "" {
		limit, err = strconv.Atoi(limitStr)
		if err != nil || limit < 1 {
			http.Error(w, "invalid limit", http.StatusBadRequest)
			return
		}
	}
	if limit > 1000 {
		limit = 1000
	}

	var beforeID int64
	if beforeIDStr := query.Get("before_id"); beforeIDStr != "" {
		beforeID, err = strconv.ParseInt(beforeIDStr, 10, 64)
		if err != nil || beforeID < 1 {
			http.Error(w, "invalid before_id", http.StatusBadRequest)
			return
		}
	}

	history, hasMore, err := s.store.ListHistoryPage(id, storage.HistoryListOptions{
		Kind:     strings.TrimSpace(query.Get("kind")),
		Query:    strings.TrimSpace(query.Get("q")),
		BeforeID: beforeID,
		Limit:    limit,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	var nextBeforeID *int64
	if hasMore && len(history) > 0 {
		next := history[len(history)-1].ID
		nextBeforeID = &next
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(historyListResponse{
		Entries:      history,
		HasMore:      hasMore,
		NextBeforeID: nextBeforeID,
	})
}

func (s *Server) deleteHistoryEntry(w http.ResponseWriter, r *http.Request) {
	_, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	entryIDStr := chi.URLParam(r, "entryID")
	entryID, err := strconv.ParseInt(entryIDStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid entry ID", http.StatusBadRequest)
		return
	}
	if err := s.store.DeleteHistoryEntry(id, entryID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listLogs(w http.ResponseWriter, r *http.Request) {
	_, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	fromStr := r.URL.Query().Get("from")
	toStr := r.URL.Query().Get("to")
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))

	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 1000 {
		limit = 100
	}

	var from, to storage.SQLiteTime
	if fromStr != "" {
		t, err := time.Parse(time.RFC3339, fromStr)
		if err != nil {
			http.Error(w, "invalid 'from' date: must be RFC3339 format", http.StatusBadRequest)
			return
		}
		from.Time = t
	}
	if toStr != "" {
		t, err := time.Parse(time.RFC3339, toStr)
		if err != nil {
			http.Error(w, "invalid 'to' date: must be RFC3339 format", http.StatusBadRequest)
			return
		}
		to.Time = t
	}

	entries, total, report, err := s.store.LogRangeByDateReport(id, from, to, limit, (page-1)*limit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"entries": entries,
		"total":   total,
		"page":    page,
		"limit":   limit,
		// Some archived period in the range could not be read.
		"incomplete": report.Incomplete,
	})
}

func (s *Server) listLiveLogs(w http.ResponseWriter, r *http.Request) {
	sess, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	afterID, _ := strconv.ParseInt(r.URL.Query().Get("after_id"), 10, 64)
	if afterID < 0 {
		afterID = 0
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit < 1 || limit > 1000 {
		limit = 500
	}

	logs, err := s.store.LogsSinceID(id, afterID, limit+1)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	hasMore := len(logs) > limit
	if hasMore {
		logs = logs[:limit]
	}

	entries := make([]session.ClientLogEntry, 0, len(logs))
	var latestID int64
	for _, entry := range logs {
		entries = append(entries, clientLogEntryForSession(sess, entry))
		if entry.ID > latestID {
			latestID = entry.ID
		}
	}
	if latestID == 0 {
		latestID = afterID
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"entries":   entries,
		"has_more":  hasMore,
		"latest_id": latestID,
	})
}

func (s *Server) listSearch(w http.ResponseWriter, r *http.Request) {
	_, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	query := r.URL.Query().Get("q")
	if query == "" {
		http.Error(w, "query is required", http.StatusBadRequest)
		return
	}

	beforeID, _ := strconv.ParseInt(r.URL.Query().Get("before_id"), 10, 64)
	if beforeID == 0 {
		beforeID = 9223372036854775807
	}

	page, err := s.store.SearchLogsPage(id, "", query, 5, beforeID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	groups, cursor := page.Groups, page.Cursor

	loc := s.resolveRequestLocation(id, r.URL.Query().Get("tz"))
	localGroups := make([][]logEntryWithTZ, len(groups))
	for i, group := range groups {
		localGroups[i] = logEntriesInLocation(group, loc)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"groups": localGroups,
		"cursor": cursor,
		// Some archived period could not be read: older matches may be missing.
		"incomplete": page.Incomplete,
	})
}

func (s *Server) getLogContext(w http.ResponseWriter, r *http.Request) {
	_, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	entryID, _ := strconv.ParseInt(chi.URLParam(r, "entryID"), 10, 64)
	before, _ := strconv.Atoi(r.URL.Query().Get("before"))
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))

	if before == 0 && after == 0 {
		before = 20
		after = 20
	}

	// The entry may be a search hit in a log archive; its context crosses into
	// the neighbouring archive or the main database at the edges.
	allEntries, err := s.store.LogContext(id, entryID, before, after)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		http.Error(w, "entry not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	loc := s.resolveRequestLocation(id, r.URL.Query().Get("tz"))

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(logEntriesInLocation(allEntries, loc))
}

func (s *Server) downloadLogs(w http.ResponseWriter, r *http.Request) {
	_, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	fromStr := r.URL.Query().Get("from")
	toStr := r.URL.Query().Get("to")
	loc := s.resolveRequestLocation(id, r.URL.Query().Get("tz"))

	var from, to storage.SQLiteTime
	if fromStr != "" {
		t, err := time.Parse(time.RFC3339, fromStr)
		if err != nil {
			http.Error(w, "invalid 'from' date: must be RFC3339 format", http.StatusBadRequest)
			return
		}
		from.Time = t
	}
	if toStr != "" {
		t, err := time.Parse(time.RFC3339, toStr)
		if err != nil {
			http.Error(w, "invalid 'to' date: must be RFC3339 format", http.StatusBadRequest)
			return
		}
		to.Time = t
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=logs.txt")

	// Archived days included: the stream runs through the log archives first.
	report, err := s.store.StreamPlainLog(id, from, to, func(record storage.LogRecord) error {
		_, err := fmt.Fprintf(w, "[%s] %s\n", record.CreatedAt.Time.In(loc).Format("2006-01-02 15:04:05 -0700"), record.PlainText)
		return err
	})
	// The status is sent already: an incomplete download says so in its last
	// line instead of ending as if it were whole.
	if trailer := exportIncompleteNote(report, err); trailer != "" {
		fmt.Fprintf(w, "[%s]\n", trailer)
	}
	if err != nil {
		log.Printf("log download: %v", err)
	}
}

// resolveRequestLocation picks the timezone used to present historical
// timestamps: the request's `tz` param when it parses, otherwise the session's
// stored timezone, otherwise UTC.
func (s *Server) resolveRequestLocation(sessionID int64, tz string) *time.Location {
	if tz = strings.TrimSpace(tz); tz != "" {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	if record, err := s.store.GetSession(sessionID); err == nil {
		return storage.LoadLocationOrUTC(record.Timezone)
	}
	return time.UTC
}

// logEntryWithTZ overrides the UTC-only created_at serialization of
// storage.LogEntry with a string rendered in the requested location (RFC3339,
// explicit offset) so the calendar day is unambiguous.
type logEntryWithTZ struct {
	storage.LogEntry
	CreatedAt string `json:"created_at"`
}

func logEntriesInLocation(entries []storage.LogEntry, loc *time.Location) []logEntryWithTZ {
	out := make([]logEntryWithTZ, len(entries))
	for i, e := range entries {
		created := ""
		if !e.CreatedAt.Time.IsZero() {
			created = e.CreatedAt.Time.In(loc).Format(time.RFC3339Nano)
		}
		out[i] = logEntryWithTZ{LogEntry: e, CreatedAt: created}
	}
	return out
}

// Session Profiles

func (s *Server) listSessionProfiles(w http.ResponseWriter, r *http.Request) {
	_, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	profiles, err := s.store.GetSessionProfiles(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(profiles)
}

func (s *Server) listSessionHotkeys(w http.ResponseWriter, r *http.Request) {
	_, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	profileIDs, err := s.store.GetOrderedProfileIDs(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	hotkeys, err := s.store.LoadHotkeysForProfiles(profileIDs)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	result := make([]session.HotkeyJSON, 0, len(hotkeys))
	for _, hk := range hotkeys {
		result = append(result, session.HotkeyJSON{
			Shortcut:    hk.Shortcut,
			Command:     hk.Command,
			MobileRow:   hk.MobileRow,
			MobileOrder: hk.MobileOrder,
		})
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

func (s *Server) listSessionGroups(w http.ResponseWriter, r *http.Request) {
	_, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	profileIDs, err := s.store.GetOrderedProfileIDs(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if len(profileIDs) == 0 {
		profiles, _ := s.store.ListProfiles()
		for _, p := range profiles {
			profileIDs = append(profileIDs, p.ID)
		}
	}

	var allGroups []storage.UnifiedGroupSummary
	seen := make(map[string]int) // name -> index in allGroups

	for _, pid := range profileIDs {
		groups, err := s.store.ListUnifiedGroups(pid)
		if err != nil {
			continue
		}
		for _, g := range groups {
			if idx, ok := seen[g.GroupName]; !ok {
				seen[g.GroupName] = len(allGroups)
				allGroups = append(allGroups, g)
			} else {
				allGroups[idx].TotalCount += g.TotalCount
				allGroups[idx].EnabledCount += g.EnabledCount
				allGroups[idx].DisabledCount += g.DisabledCount
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(allGroups)
}

func (s *Server) toggleSessionGroup(w http.ResponseWriter, r *http.Request) {
	sess, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	name := chi.URLParam(r, "name")

	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	profileIDs, err := s.store.GetOrderedProfileIDs(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// Same fallback as listSessionGroups: fresh session with no profiles
	// should be able to toggle groups from all available profiles.
	if len(profileIDs) == 0 {
		profiles, _ := s.store.ListProfiles()
		for _, p := range profiles {
			profileIDs = append(profileIDs, p.ID)
		}
	}

	for _, pid := range profileIDs {
		_ = s.store.SetUnifiedGroupEnabled(pid, name, req.Enabled)
	}

	if sess != nil {
		sess.NotifySettingsChanged("aliases")
		sess.NotifySettingsChanged("triggers")
		sess.NotifySettingsChanged("highlights")
	}

	w.WriteHeader(http.StatusOK)
}

func (s *Server) addProfileToSession(w http.ResponseWriter, r *http.Request) {
	sess, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var req struct {
		ProfileID  int64 `json:"profile_id"`
		OrderIndex int   `json:"order_index"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.AddProfileToSession(id, req.ProfileID, req.OrderIndex); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if sess != nil {
		sess.NotifySettingsChanged("profiles")
	}
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) reorderSessionProfiles(w http.ResponseWriter, r *http.Request) {
	sess, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var req []storage.ProfileOrder
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.ReorderSessionProfiles(id, req); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if sess != nil {
		sess.NotifySettingsChanged("profiles")
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) removeProfileFromSession(w http.ResponseWriter, r *http.Request) {
	sess, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	profileID, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.RemoveProfileFromSession(id, profileID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if sess != nil {
		sess.NotifySettingsChanged("profiles")
	}
	w.WriteHeader(http.StatusNoContent)
}

// Profiles CRUD

func (s *Server) listProfiles(w http.ResponseWriter, r *http.Request) {
	profiles, err := s.store.ListProfiles()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(profiles)
}

func (s *Server) createProfile(w http.ResponseWriter, r *http.Request) {
	var req storage.Profile
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	p, err := s.store.CreateProfile(req.Name, req.Description)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(p)
}

func (s *Server) updateProfile(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var req storage.Profile
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	req.ID = pid
	if err := s.store.UpdateProfile(req); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "profiles")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteProfile(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.DeleteProfile(pid); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "profiles")
	w.WriteHeader(http.StatusNoContent)
}

// Profile Aliases

func (s *Server) listProfileAliases(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	aliases, err := s.store.ListAliases(pid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(aliases)
}

func (s *Server) createProfileAlias(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var a storage.AliasRule
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.SaveAlias(pid, a.Name, a.Template, a.Enabled, a.GroupName); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "aliases")
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) updateProfileAlias(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid alias id", http.StatusBadRequest)
		return
	}

	var a storage.AliasRule
	if err := json.NewDecoder(r.Body).Decode(&a); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	a.ID = id
	a.ProfileID = pid
	if err := s.store.UpdateAlias(a); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "aliases")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteProfileAlias(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid alias id", http.StatusBadRequest)
		return
	}

	if err := s.store.DeleteAliasByID(id, pid); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "aliases")
	w.WriteHeader(http.StatusNoContent)
}

type profileTimerResponse struct {
	ProfileID     int64                              `json:"profile_id"`
	Name          string                             `json:"name"`
	Icon          string                             `json:"icon"`
	CycleMS       int                                `json:"cycle_ms"`
	RepeatMode    string                             `json:"repeat_mode"`
	Subscriptions []storage.ProfileTimerSubscription `json:"subscriptions"`
}

func (s *Server) listProfileTimers(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	timers, err := s.store.GetProfileTimers(pid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	result := make([]profileTimerResponse, 0, len(timers))
	for _, timer := range timers {
		subs, err := s.store.GetProfileTimerSubscriptions(pid, timer.Name)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if subs == nil {
			subs = []storage.ProfileTimerSubscription{}
		}
		result = append(result, profileTimerResponse{
			ProfileID:     timer.ProfileID,
			Name:          timer.Name,
			Icon:          timer.Icon,
			CycleMS:       timer.CycleMS,
			RepeatMode:    timer.RepeatMode,
			Subscriptions: subs,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}

func (s *Server) createOrUpdateProfileTimer(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var timer storage.ProfileTimer
	if err := json.NewDecoder(r.Body).Decode(&timer); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	timer.ProfileID = pid

	if timer.Name == "" {
		http.Error(w, "timer name is required", http.StatusBadRequest)
		return
	}
	if timer.CycleMS <= 0 {
		http.Error(w, "cycle_ms must be > 0", http.StatusBadRequest)
		return
	}
	if timer.RepeatMode == "" {
		timer.RepeatMode = "repeating"
	}
	if timer.RepeatMode != "repeating" && timer.RepeatMode != "one_shot" {
		http.Error(w, "repeat_mode must be 'repeating' or 'one_shot'", http.StatusBadRequest)
		return
	}

	if err := s.store.SaveProfileTimer(timer); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	s.notifyProfileChanged(pid, "timers")
	w.WriteHeader(http.StatusOK)
}

func (s *Server) deleteProfileTimer(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	name := chi.URLParam(r, "name")

	if err := s.store.DeleteProfileTimer(pid, name); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	if err := s.store.ClearProfileTimerSubscriptions(pid, name); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	s.notifyProfileChanged(pid, "timers")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) createOrUpdateProfileTimerSubscription(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	name := chi.URLParam(r, "name")

	var sub storage.ProfileTimerSubscription
	if err := json.NewDecoder(r.Body).Decode(&sub); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	sub.ProfileID = pid
	sub.TimerName = name

	if sub.Second < 0 {
		http.Error(w, "second must be >= 0", http.StatusBadRequest)
		return
	}
	if sub.SortOrder < 0 {
		http.Error(w, "sort_order must be >= 0", http.StatusBadRequest)
		return
	}
	if sub.IsBulk {
		sub.IsRemoval = true
		sub.Command = ""
	}
	if sub.IsRemoval {
		if !sub.IsBulk && sub.Command == "" {
			http.Error(w, "command is required for exact removal", http.StatusBadRequest)
			return
		}
	} else {
		if sub.Command == "" {
			http.Error(w, "command is required for subscription", http.StatusBadRequest)
			return
		}
		sub.IsBulk = false
	}

	// A subscription hangs off a declared timer (profile_timer_subscriptions
	// references profile_timers). The Settings UI only offers it inside one, so a
	// missing declaration is a stale page or a direct API call: a missing parent.
	declared, err := s.store.HasProfileTimer(pid, name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if !declared {
		http.Error(w, fmt.Sprintf("timer %q is not declared in this profile; add the timer first", name), http.StatusNotFound)
		return
	}

	if err := s.store.SaveProfileTimerSubscription(sub); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	s.notifyProfileChanged(pid, "timers")
	w.WriteHeader(http.StatusOK)
}

func (s *Server) deleteProfileTimerSubscription(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	name := chi.URLParam(r, "name")
	secondStr := chi.URLParam(r, "second")
	sortOrderStr := chi.URLParam(r, "sortOrder")

	second, err := strconv.Atoi(secondStr)
	if err != nil {
		http.Error(w, "invalid second", http.StatusBadRequest)
		return
	}
	sortOrder, err := strconv.Atoi(sortOrderStr)
	if err != nil {
		http.Error(w, "invalid sortOrder", http.StatusBadRequest)
		return
	}

	if err := s.store.DeleteProfileTimerSubscription(pid, name, second, sortOrder); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	s.notifyProfileChanged(pid, "timers")
	w.WriteHeader(http.StatusNoContent)
}

// Profile Triggers

func (s *Server) listProfileTriggers(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	triggers, err := s.store.ListTriggers(pid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(triggers)
}

func (s *Server) createProfileTrigger(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// A client that does not send pattern_syntax or priority made a regexp at
	// the default priority, as before they existed.
	t := storage.TriggerRule{PatternSyntax: rulepattern.Regex, Priority: storage.DefaultTriggerPriority}
	if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	t.ProfileID = pid
	if err := validateRulePattern(t.Pattern, t.PatternSyntax); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.CreateTrigger(t); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "triggers")
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) updateProfileTrigger(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid trigger id", http.StatusBadRequest)
		return
	}

	// Fields the request leaves out keep their stored values (a client that
	// does not know pattern_syntax or priority must not reset them).
	var t storage.TriggerRule
	if existing, err := s.store.GetTrigger(id); err == nil && existing.ProfileID == pid {
		t = *existing
	}
	if err := json.NewDecoder(r.Body).Decode(&t); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	t.ID = id
	t.ProfileID = pid
	if err := validateRulePattern(t.Pattern, t.PatternSyntax); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.UpdateTrigger(t); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "triggers")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteProfileTrigger(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid trigger id", http.StatusBadRequest)
		return
	}

	if err := s.store.DeleteTriggerByID(id, pid); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "triggers")
	w.WriteHeader(http.StatusNoContent)
}

// Profile Highlights

func (s *Server) listProfileHighlights(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	highlights, err := s.store.ListHighlights(pid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(highlights)
}

func (s *Server) createProfileHighlight(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h := storage.HighlightRule{PatternSyntax: rulepattern.Regex}
	if err := json.NewDecoder(r.Body).Decode(&h); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.ProfileID = pid
	if err := validateRulePattern(h.Pattern, h.PatternSyntax); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.CreateHighlight(h); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "highlights")
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) updateProfileHighlight(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid highlight id", http.StatusBadRequest)
		return
	}

	var h storage.HighlightRule
	if existing, err := s.store.GetHighlight(id); err == nil && existing.ProfileID == pid {
		h = *existing
	}
	if err := json.NewDecoder(r.Body).Decode(&h); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.ID = id
	h.ProfileID = pid
	if err := validateRulePattern(h.Pattern, h.PatternSyntax); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.UpdateHighlight(h); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "highlights")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteProfileHighlight(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid highlight id", http.StatusBadRequest)
		return
	}

	if err := s.store.DeleteHighlightByID(id, pid); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "highlights")
	w.WriteHeader(http.StatusNoContent)
}

// Profile Substitutions

func (s *Server) listProfileSubs(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	subs, err := s.store.ListSubstitutes(pid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(subs)
}

func (s *Server) createProfileSub(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	sub := storage.SubstituteRule{PatternSyntax: rulepattern.Regex}
	if err := json.NewDecoder(r.Body).Decode(&sub); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	sub.ProfileID = pid
	if err := validateRulePattern(sub.Pattern, sub.PatternSyntax); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.CreateSubstitute(sub); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "subs")
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) updateProfileSub(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid sub id", http.StatusBadRequest)
		return
	}

	var sub storage.SubstituteRule
	if existing, err := s.store.GetSubstitute(id); err == nil && existing.ProfileID == pid {
		sub = *existing
	}
	if err := json.NewDecoder(r.Body).Decode(&sub); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	sub.ID = id
	sub.ProfileID = pid
	if err := validateRulePattern(sub.Pattern, sub.PatternSyntax); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.UpdateSubstitute(sub); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "subs")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteProfileSub(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid sub id", http.StatusBadRequest)
		return
	}

	if err := s.store.DeleteSubstituteByID(id, pid); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "subs")
	w.WriteHeader(http.StatusNoContent)
}

// Profile Hotkeys

func (s *Server) listProfileHotkeys(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	hotkeys, err := s.store.ListHotkeys(pid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(hotkeys)
}

func (s *Server) createProfileHotkey(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var h storage.HotkeyRule
	if err := json.NewDecoder(r.Body).Decode(&h); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	_, err = s.store.CreateHotkey(pid, h.Shortcut, h.Command, h.MobileRow, h.MobileOrder)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "hotkeys")
	w.WriteHeader(http.StatusCreated)
}

func (s *Server) updateProfileHotkey(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid hotkey id", http.StatusBadRequest)
		return
	}

	var h storage.HotkeyRule
	if err := json.NewDecoder(r.Body).Decode(&h); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.ID = id
	h.ProfileID = pid
	if err := s.store.UpdateHotkey(h); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "hotkeys")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteProfileHotkey(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid hotkey id", http.StatusBadRequest)
		return
	}

	if err := s.store.DeleteHotkeyByID(id, pid); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "hotkeys")
	w.WriteHeader(http.StatusNoContent)
}

// Profile Groups

func (s *Server) listProfileGroups(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	groups, err := s.store.ListUnifiedGroups(pid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(groups)
}

func (s *Server) toggleProfileGroup(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var payload struct {
		GroupName string `json:"group_name"`
		Enabled   bool   `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.store.SetUnifiedGroupEnabled(pid, strings.TrimSpace(payload.GroupName), payload.Enabled); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.notifyProfileChanged(pid, "aliases")
	s.notifyProfileChanged(pid, "triggers")
	s.notifyProfileChanged(pid, "highlights")
	s.notifyProfileChanged(pid, "subs")
	w.WriteHeader(http.StatusNoContent)
}

// Sessions Base Methods

func (s *Server) listSessions(w http.ResponseWriter, r *http.Request) {
	sessions, err := s.manager.ListSessions()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(sessions)
}

func (s *Server) createSession(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Name      string `json:"name"`
		Host      string `json:"mud_host"`
		Port      int    `json:"mud_port"`
		AnsiTheme string `json:"ansi_theme"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	record, err := s.manager.CreateSession(payload.Name, payload.Host, payload.Port)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if payload.AnsiTheme != "" {
		record.AnsiTheme = storage.NormalizeAnsiTheme(payload.AnsiTheme)
		if err := s.manager.UpdateSession(record); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	// A server with a known room format (mapref's host table) starts with it;
	// any other host keeps the default (NULL).
	if _, err := s.store.SetSessionMapperFormatIfUnset(record.ID, mapref.DefaultFormatForHost(record.MudHost)); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(record)
}

func (s *Server) updateSession(w http.ResponseWriter, r *http.Request) {
	sess, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var record storage.SessionRecord
	if err := json.NewDecoder(r.Body).Decode(&record); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	record.ID = id
	before, _ := s.store.GetSession(id)
	if err := s.manager.UpdateSession(record); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// Pointing a session at a server with a known room format picks that format,
	// but only when the host really moved to it and the session stores no format
	// of its own: a specific format the player picked is never overwritten, and
	// "Default" picked after the switch stays until the host changes again.
	// "Default" is stored as NULL, not as a choice, so moving the session to
	// another host and back to this one picks the host's format again.
	if format := mapref.DefaultFormatForHost(record.MudHost); format != "" && format != mapref.DefaultFormatForHost(before.MudHost) {
		wrote, err := s.store.SetSessionMapperFormatIfUnset(id, format)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if wrote && sess != nil {
			sess.LoadMapperProfile()
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request) {
	_, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.manager.DeleteSession(id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) connectSession(w http.ResponseWriter, r *http.Request) {
	_, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if _, err := s.manager.Connect(id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) disconnectSession(w http.ResponseWriter, r *http.Request) {
	_, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.manager.Disconnect(id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// Websockets

// wsWriteTimeout bounds one frame write. A client whose TCP window stays full
// that long is closed and reconnects.
const wsWriteTimeout = 10 * time.Second

// The handler serves a client's next request only while at most this much of
// what it was sent is still waiting. A reading client's queue is near empty
// between requests; a restore is seven messages, and restore_begin, the big
// one, is usually already being written. So only a client that has stopped
// reading waits here.
const (
	wsRequestBacklogMessages = 64
	wsRequestBacklogBytes    = 1 << 20
)

func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	log.Printf("websocket connect requested: remote=%s path=%s", r.RemoteAddr, r.URL.Path)
	ws, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("websocket upgrade failed: %v", err)
		return
	}
	log.Printf("websocket upgraded: remote=%s", r.RemoteAddr)

	// Every frame this connection gets goes through its one outbox: session
	// broadcasts, app-level listener events, and the replies and restore
	// written below. Its writer goroutine is the socket's only data writer
	// (gorilla's automatic pong uses WriteControl, which may run alongside), so
	// the order of Send calls is the order on the wire, and a client that stops
	// reading costs nobody else anything: past the outbox bounds it is cut off.
	remote := ws.RemoteAddr().String()
	outbox := session.NewOutbox(session.OutboxConfig{
		Name:  remote,
		Limit: s.wsOutboxLimit,
		Encode: func(msg session.ServerMsg) ([]byte, error) {
			return json.Marshal(localizeMapperServerMsg(s.mapperLanguage(), msg))
		},
		Write: func(data []byte) error {
			_ = ws.SetWriteDeadline(time.Now().Add(wsWriteTimeout))
			return ws.WriteMessage(websocket.TextMessage, data)
		},
		// Closing the socket also ends the read loop below, which runs the
		// one cleanup path.
		CloseConn: func() { _ = ws.Close() },
	})
	writeJSON := outbox.Send

	var currentSess *session.Session
	var clientID int

	detach := func() {
		if currentSess != nil {
			currentSess.DetachClient(clientID)
			currentSess = nil
		}
	}
	defer func() {
		detach()
		outbox.Close()
		<-outbox.Done()
	}()

	sessIDStr := r.URL.Query().Get("session_id")
	clientTZ := r.URL.Query().Get("tz")
	var urlSessionID int64
	if sessIDStr != "" {
		if id, err := strconv.ParseInt(sessIDStr, 10, 64); err == nil {
			urlSessionID = id
			if sess, ok := s.manager.GetSession(id); ok {
				currentSess = sess
			}
		}
	}

	// App-level events (map sets, active map set, language) reach this tab
	// through the listener whenever it has no live session to fan them out,
	// e.g. a first-run window importing maps before it ever connected.
	appEvents := s.manager.AddListener(urlSessionID, outbox.Send)
	defer appEvents.Remove()

	var initialStatus string
	switch {
	case currentSess != nil:
		initialStatus = "connected"
	case sessIDStr != "":
		initialStatus = "disconnected"
	default:
		initialStatus = "no session"
	}
	if err := writeJSON(session.ServerMsg{Type: "status", Status: initialStatus}); err != nil {
		log.Printf("websocket initial status send failed: %v", err)
		return
	}

	if currentSess != nil {
		currentSess.ApplyClientTimezone(clientTZ)
		// Attach before taking restore snapshots. A route completion that races
		// restore is then delivered to this client; UI generation checks discard
		// any older active snapshot rather than leaving a phantom Stop button.
		clientID = currentSess.AttachClient(remote, outbox.Send)
		appEvents.Attach(urlSessionID, currentSess)
		if err := s.sendRestoreState(currentSess, writeJSON); err != nil {
			log.Printf("websocket restore state failed: %v", err)
			return
		}
	}

	for {
		// Read the next request only once this client has taken most of what
		// it was sent. A client that stops reading but keeps asking (each
		// attach is DB work and a restore_begin of up to hundreds of KB) would
		// otherwise pile replies up to the outbox bounds; this way it is held
		// back by its own TCP window, as when replies were written here
		// directly. Commands stay in order, and the wait ends as soon as the
		// connection does.
		if err := outbox.WaitBelow(wsRequestBacklogMessages, wsRequestBacklogBytes, session.DefaultOutboxMaxAge); err != nil {
			log.Printf("websocket %s: not reading requests: %v", remote, err)
			return
		}
		_, payload, err := ws.ReadMessage()
		if err != nil {
			log.Printf("websocket read failed: %v", err)
			return
		}

		message := parseClientMessage(payload)
		switch message.Method {
		case "attach":
			detach()
			appEvents.Attach(message.SessID, nil)
			if id := message.SessID; id != 0 {
				if sess, ok := s.manager.GetSession(id); ok {
					currentSess = sess
					currentSess.ApplyClientTimezone(clientTZ)
					if err := writeJSON(session.ServerMsg{Type: "status", Status: "connected"}); err != nil {
						log.Printf("websocket status send failed: %v", err)
						return
					}
					clientID = sess.AttachClient(remote, outbox.Send)
					appEvents.Attach(id, sess)
					if err := s.sendRestoreState(sess, writeJSON); err != nil {
						log.Printf("websocket restore state failed: %v", err)
						return
					}
				} else if err := writeJSON(session.ServerMsg{Type: "status", Status: "disconnected"}); err != nil {
					log.Printf("websocket status send failed: %v", err)
					return
				}
			} else if err := writeJSON(session.ServerMsg{Type: "status", Status: "no session"}); err != nil {
				log.Printf("websocket status send failed: %v", err)
				return
			}
		case "variables":
			if currentSess == nil {
				continue
			}
			variables, err := currentSess.CurrentVariables()
			if err != nil {
				log.Printf("load variables failed: %v", err)
				return
			}
			if err := writeJSON(session.ServerMsg{Type: "variables", Variables: variables}); err != nil {
				log.Printf("websocket variables send failed: %v", err)
				return
			}
		case "send":
			if currentSess == nil {
				continue
			}

			command := message.Value
			source := strings.TrimSpace(message.Source)

			// Only trim if it's not a direct empty input intent
			if command != "" || source != "input" {
				command = strings.TrimSpace(command)
			}

			if command == "" && source != "input" {
				continue
			}

			commands, err := currentSess.SendCommandWithTrace(command, source)
			if err != nil {
				if trace, nonfatal := mapWalkBarrierTrace(message.ClientCommandID, commands, session.IsMapWalkManualBarrier(err)); nonfatal {
					// This is an expected pacing response, not a broken MUD
					// transport. Resolve the client command explicitly with any
					// already-sent alias prefix, then retain the socket for the
					// stopping map-walk event.
					if trace != nil {
						if err := writeJSON(*trace); err != nil {
							log.Printf("websocket command trace rejection failed: %v", err)
							return
						}
					}
					continue
				}
				log.Printf("send command failed: %v", err)
				return
			}
			if message.ClientCommandID != "" {
				if err := writeJSON(session.ServerMsg{Type: "command_trace", ClientCommandID: message.ClientCommandID, Commands: commands}); err != nil {
					log.Printf("websocket command trace send failed: %v", err)
					return
				}
			}
		}
	}
}

// mapWalkBarrierTrace preserves the already-sent prefix of a multi-command
// input while telling the websocket loop that the movement barrier is nonfatal.
func mapWalkBarrierTrace(clientCommandID string, commands []string, barrier bool) (*session.ServerMsg, bool) {
	if !barrier {
		return nil, false
	}
	if clientCommandID == "" {
		return nil, true
	}
	return &session.ServerMsg{Type: "command_trace", ClientCommandID: clientCommandID, Commands: commands}, true
}

func parseClientMessage(payload []byte) clientMessage {
	trimmed := strings.TrimSpace(string(payload))
	if trimmed == "" {
		return clientMessage{}
	}

	var message clientMessage
	if err := json.Unmarshal(payload, &message); err == nil && message.Method != "" {
		return message
	}

	return clientMessage{Method: "send", Value: trimmed, Source: "input"}
}

func (s *Server) sendRestoreState(sess *session.Session, writeJSON func(session.ServerMsg) error) error {
	restoreStarted := time.Now()
	var cursorDuration, logsDuration, historyDuration, variablesDuration, hotkeysDuration, writeDuration time.Duration

	cursorStarted := restoreStarted
	restoreCursor, err := s.store.LatestVisibleLogID(sess.SessionID())
	if err != nil {
		return err
	}
	if s.restoreAfterCursorHook != nil {
		if err := s.restoreAfterCursorHook(sess); err != nil {
			return err
		}
	}
	cursorDuration = time.Since(cursorStarted)

	logsStarted := time.Now()
	logsPerBuffer, err := sess.RecentLogsPerBuffer(500)
	if err != nil {
		return err
	}

	buffers := make(map[string][]session.ClientLogEntry, len(logsPerBuffer))
	for bufName, logs := range logsPerBuffer {
		entries := make([]session.ClientLogEntry, 0, len(logs))
		for _, entry := range logs {
			cle := clientLogEntryForSession(sess, entry)
			if cle.Buffer == "" {
				cle.Buffer = bufName
			}
			entries = append(entries, cle)
		}
		buffers[bufName] = entries
	}
	logsDuration = time.Since(logsStarted)

	historyStarted := time.Now()
	history, err := sess.RecentInputHistory(500)
	if err != nil {
		return err
	}
	historyDuration = time.Since(historyStarted)

	variablesStarted := time.Now()
	variables, err := sess.CurrentVariables()
	if err != nil {
		return err
	}
	variablesDuration = time.Since(variablesStarted)

	// Include current timers
	timers := sess.TimerSnapshots()

	begin := session.ServerMsg{
		Type:          "restore_begin",
		History:       history,
		Variables:     variables,
		Buffers:       buffers,
		Timers:        timers,
		RestoreCursor: &restoreCursor,
	}

	hotkeysStarted := time.Now()
	profileIDs, _ := s.store.GetOrderedProfileIDs(sess.SessionID())
	hotkeys, _ := s.store.LoadHotkeysForProfiles(profileIDs)
	for _, hk := range hotkeys {
		begin.Hotkeys = append(begin.Hotkeys, session.HotkeyJSON{
			Shortcut:    hk.Shortcut,
			Command:     hk.Command,
			MobileRow:   hk.MobileRow,
			MobileOrder: hk.MobileOrder,
		})
	}
	hotkeysDuration = time.Since(hotkeysStarted)

	// Measure only the direct writeJSON calls (encoding and queueing for the
	// connection's writer). Snapshot construction and the in-memory
	// profile/room lookups remain outside this stage.
	writeJSONMeasured := func(message session.ServerMsg) error {
		started := time.Now()
		err := writeJSON(message)
		writeDuration += time.Since(started)
		return err
	}
	if err := writeJSONMeasured(begin); err != nil {
		return err
	}

	// Room-format status, sent on EVERY restore (connect and reload).
	//
	// It has to be here, not only broadcast at resolve time, because the resolve
	// almost never has an audience: `make run` passes --mud, so Manager.Connect —
	// and therefore LoadMapperProfile — runs BEFORE the HTTP server listens, with
	// zero clients attached. broadcastMsg and BroadcastEcho both drop on an empty
	// client map, and the echo is not persisted to the log store, so on the
	// owner's actual startup path the only surviving notice of a broken profile
	// was the server log. The same loss happens on any page reload. The session
	// keeps the status in memory, so replaying it at restore covers both.
	if ref, name, warn := sess.MapperProfileStatus(); name != "" || warn != "" {
		if err := writeJSONMeasured(session.ServerMsg{
			Type:               "mapper_profile",
			MapperFormat:       ref,
			MapperProfileID:    sess.MapperProfileRowID(),
			MapperProfileName:  name,
			MapperProfileError: warn,
			MapperDoorOpen:     sess.MapperDoorOpenTemplate(),
		}); err != nil {
			return err
		}
	}

	// The live room block, which the `room` broadcast delivers only to clients
	// attached when it was parsed. The page's socket opens before the player
	// connects and attaches only after /connect has started the read loop, so
	// the MUD's first room usually arrives in between and reached nobody; the
	// map pane's own map-live-room fetch ran before connect. Without this the
	// pane offered no «Записать комнату» until the player looked or moved.
	// Same rule as map-live-room: an obscured block is not a recordable room.
	if room, seen := sess.LastRoomEvent(); seen {
		if err := writeJSONMeasured(session.ServerMsg{Type: "room", RoomHint: room.Hint, RoomDesc: room.Desc, RoomExits: room.Exits, RoomBrief: room.Brief, RoomNoColumn: room.NoColumn}); err != nil {
			return err
		}
	}

	// The tracker itself is in-memory, so a page reload needs its current
	// position replayed just like the mapper profile above. Build the snapshot
	// under the session lock, then write it after that lock has been released.
	if position, ok := sess.RoomPositionSnapshot(); ok {
		if err := writeJSONMeasured(position); err != nil {
			return err
		}
	}
	if scan, ok := sess.RoomScanSnapshot(); ok {
		if err := writeJSONMeasured(scan); err != nil {
			return err
		}
	}
	if panels, ok := sess.ScriptPanelsFrame(); ok {
		if err := writeJSONMeasured(panels); err != nil {
			return err
		}
	}
	// The one-step death-trap permission is session state; a reloaded or new
	// tab must show the same armed/disarmed state as the others.
	if err := writeJSONMeasured(sess.DeathTrapStepMsg()); err != nil {
		return err
	}
	recording := sess.MapRecordingState()
	if err := writeJSONMeasured(session.ServerMsg{Type: "map_recording_state", MapRecording: &recording}); err != nil {
		return err
	}
	walk, _ := sess.MapWalkSnapshot()
	// Always replay an explicit stopped snapshot. A transient browser reconnect
	// otherwise retains a cached Stop button when a route completed offline.
	if err := writeJSONMeasured(session.ServerMsg{
		Type:          "map_walk",
		WalkActive:    walk.Active,
		WalkEpoch:     walk.Epoch,
		WalkJobID:     walk.JobID,
		WalkCurrent:   walk.Current,
		WalkTotal:     walk.Total,
		WalkReason:    walk.Reason,
		WalkState:     walk.State,
		WalkCanResume: walk.CanResume,
		WalkRevision:  walk.Revision,
		WalkAhead:     walk.Ahead,
	}); err != nil {
		return err
	}

	if err := writeJSONMeasured(session.ServerMsg{Type: "restore_end"}); err != nil {
		return err
	}

	if total := time.Since(restoreStarted); total >= 50*time.Millisecond {
		log.Printf("[latency] ws_restore session=%d total=%s cursor=%s logs=%s history=%s variables=%s hotkeys=%s write=%s", sess.SessionID(), total, cursorDuration, logsDuration, historyDuration, variablesDuration, hotkeysDuration, writeDuration)
	}

	return nil
}

func clientLogEntryForSession(sess *session.Session, entry storage.LogEntry) session.ClientLogEntry {
	text := entry.DisplayRawText()
	if sess != nil {
		text = sess.RenderLogEntry(entry)
	}
	cle := session.ClientLogEntry{
		ID:            entry.ID,
		Text:          text,
		Buffer:        entry.Buffer,
		Commands:      entry.Commands,
		BellPositions: session.BellPositionsFromOverlays(entry.Overlays),
	}
	for _, b := range entry.Buttons {
		cle.Buttons = append(cle.Buttons, session.ButtonOverlay{Label: b.Label, Command: b.Command})
	}
	return cle
}

// Profile Variables

func (s *Server) listProfileVariables(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	vars, err := s.store.ListProfileVariables(pid)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(vars)
}

func (s *Server) createProfileVariable(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var v storage.ProfileVariable
	if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	v.Name = strings.TrimSpace(v.Name)
	res, err := s.store.CreateProfileVariable(pid, v.Name, v.DefaultValue, v.Description)
	if err != nil {
		if errors.Is(err, storage.ErrInvalidVariableName) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "variables")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	json.NewEncoder(w).Encode(res)
}

func (s *Server) updateProfileVariable(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid variable id", http.StatusBadRequest)
		return
	}

	var v storage.ProfileVariable
	if err := json.NewDecoder(r.Body).Decode(&v); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	v.ID = id
	v.ProfileID = pid
	v.Name = strings.TrimSpace(v.Name)
	if err := s.store.UpdateProfileVariable(v); err != nil {
		if errors.Is(err, storage.ErrInvalidVariableName) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if errors.Is(err, storage.ErrProfileVariableNotFound) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "variables")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteProfileVariable(w http.ResponseWriter, r *http.Request) {
	pid, err := s.getProfileID(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	idStr := chi.URLParam(r, "id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "invalid variable id", http.StatusBadRequest)
		return
	}

	if err := s.store.DeleteProfileVariable(id, pid); err != nil {
		if errors.Is(err, storage.ErrProfileVariableNotFound) {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.notifyProfileChanged(pid, "variables")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listResolvedVariables(w http.ResponseWriter, r *http.Request) {
	_, id, err := s.getSession(r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	vars, err := s.store.ListResolvedVariablesForSession(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(vars)
}
