package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"strconv"
	"strings"

	// Embed the IANA timezone database into the binary so per-session zones
	// (e.g. "America/Los_Angeles") resolve even on minimal runtime images that
	// ship no system tzdata (Alpine, scratch, distroless). The binary is a
	// CGO_ENABLED=0 static build, so this keeps it fully self-contained instead
	// of depending on the container having a tzdata package installed.
	_ "time/tzdata"

	"rubymud/go/internal/buildinfo"
	"rubymud/go/internal/hostapp"
	appi18n "rubymud/go/internal/i18n"
	"rubymud/go/internal/updatecheck"
	"rubymud/go/internal/web"
)

type optionalBool struct {
	value bool
	set   bool
}

func (v *optionalBool) String() string {
	return strconv.FormatBool(v.value)
}

func (v *optionalBool) Set(raw string) error {
	parsed, err := strconv.ParseBool(strings.TrimSpace(raw))
	if err != nil {
		return err
	}
	v.value = parsed
	v.set = true
	return nil
}

func (v *optionalBool) IsBoolFlag() bool { return true }

type optionalString struct {
	value string
	set   bool
}

// optionalListenAddress keeps the default separate from an explicit --listen
// so a saved Settings value can own normal starts without hiding operator
// intent. Unlike optionalString it is not secret and may appear in diagnostics.
type optionalListenAddress struct {
	value string
	set   bool
}

func (v *optionalListenAddress) String() string { return v.value }

func (v *optionalListenAddress) Set(raw string) error {
	v.value = raw
	v.set = true
	return nil
}

// String is used by flag diagnostics and must never disclose a parsed secret.
func (v *optionalString) String() string { return "" }

func (v *optionalString) Set(raw string) error {
	v.value = raw
	v.set = true
	return nil
}

func resolveMCPConfig(lookupEnv func(string) (string, bool), cliEnabled optionalBool, cliToken optionalString) (web.MCPConfig, error) {
	config := web.MCPConfig{}
	if raw, ok := lookupEnv("MUDHOST_MCP_ENABLED"); ok && !cliEnabled.set {
		enabled, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return web.MCPConfig{}, fmt.Errorf("parse MUDHOST_MCP_ENABLED: %w", err)
		}
		config.Enabled = enabled
		config.EnabledSet = true
	}
	if raw, ok := lookupEnv("MUDHOST_MCP_TOKEN"); ok {
		config.Token = strings.TrimSpace(raw)
		config.TokenSet = true
	}
	if cliEnabled.set {
		config.Enabled = cliEnabled.value
		config.EnabledSet = true
	}
	if cliToken.set {
		config.Token = strings.TrimSpace(cliToken.value)
		config.TokenSet = true
	}
	return config, nil
}

func main() {
	showVersion := flag.Bool("version", false, "Print version and exit")
	mudAddr := flag.String("mud", "", "Optional: initial MUD server address in host:port format")
	listenAddr := optionalListenAddress{value: web.DefaultWebListenAddr}
	flag.Var(&listenAddr, "listen", "HTTP listen address (overrides saved Web Access listener)")
	dbPath := flag.String("db", "data/mudhost.db", "SQLite database path")
	configDirPath := flag.String("config-dir", "", "Directory for exported profile .tt files (default: config/ next to --db)")
	migrateOnly := flag.Bool("migrate-only", false, "Run migrations and exit")
	rematerializeEdges := flag.Bool("rematerialize-edges", false,
		"Rebuild every map set's derived topology (map_edges) from its rooms and exit; hand-drawn edges are kept")
	var mcpEnabled optionalBool
	var mcpToken optionalString
	flag.Var(&mcpEnabled, "mcp", "Enable the MCP endpoint (default: MUDHOST_MCP_ENABLED or false)")
	flag.Var(&mcpToken, "mcp-token", "Bearer token for MCP (default: MUDHOST_MCP_TOKEN; empty allows loopback-only MCP)")
	pprofAddr := flag.String("pprof", "", "Serve net/http/pprof on this loopback host:port, e.g. 127.0.0.1:6060 (off by default)")
	flag.Parse()
	if *showVersion {
		fmt.Println(versionLine())
		return
	}
	if *pprofAddr != "" {
		ln, err := startPprof(*pprofAddr)
		if err != nil {
			log.Fatal(err)
		}
		log.Printf("pprof profiler on http://%s/debug/pprof/", ln.Addr())
	}

	mcpConfig, err := resolveMCPConfig(os.LookupEnv, mcpEnabled, mcpToken)
	if err != nil {
		log.Fatalf("MCP configuration: %v", err)
	}
	// Ensure the data directory and the profile export directory (default:
	// config/ next to the DB file) exist.
	configDir, err := hostapp.PrepareDirs(*dbPath, *configDirPath)
	if err != nil {
		log.Fatal(err)
	}

	store, err := hostapp.OpenStore(*dbPath)
	if err != nil {
		log.Fatal(err)
	}
	defer store.Close()

	if *migrateOnly {
		log.Println("migrations completed successfully")
		return
	}

	// Repair handle for the one guarantee materializing edges gave up: connectivity
	// used to be re-derived on every index build, so a change to `rooms` healed
	// itself; now it is stored, and a write that bypassed the Go write-path leaves
	// it stale forever and undetected. Nothing runs this automatically — scanning
	// for drift costs a
	// full derivation per set on every start.
	if *rematerializeEdges {
		ids, counts, rerr := store.RematerializeAllMapEdges()
		if rerr != nil {
			log.Fatalf("rematerialize map edges: %v", rerr)
		}
		for _, id := range ids {
			log.Printf("map set %d: %d edges", id, counts[id])
		}
		log.Printf("rematerialized topology for %d map set(s)", len(ids))
		return
	}

	basicAuth := web.BasicAuth{
		User: os.Getenv("MUDHOST_BASIC_AUTH_USER"),
		Pass: os.Getenv("MUDHOST_BASIC_AUTH_PASS"),
	}

	// Tests point the new-version check at a fake feed; loopback only.
	updateFeed, err := updatecheck.TestFeedURL(os.LookupEnv)
	if err != nil {
		log.Fatal(err)
	}

	// "auto" (a new database's interface language) follows this machine's
	// locale: detect it once, before anything is served.
	log.Printf("system language: %s", appi18n.InitSystemLocale())

	host, err := hostapp.New(store, hostapp.Options{
		ConfigDir:          configDir,
		ListenAddr:         listenAddr.value,
		ListenSet:          listenAddr.set,
		MUDAddr:            *mudAddr,
		BasicAuth:          basicAuth,
		MCP:                mcpConfig,
		UpdateCheckBaseURL: updateFeed,
	})
	if err != nil {
		log.Fatal(err)
	}
	listenerConfig := host.Listener
	if basicAuth.User != "" && basicAuth.Pass != "" {
		log.Printf("HTTP basic auth enabled for user %q", basicAuth.User)
	}
	if listenerConfig.CurrentAddr != listenerConfig.ConfiguredAddr {
		log.Printf("mudhost listener %s is an explicit --listen override; Settings will use %s next start", listenerConfig.CurrentAddr, listenerConfig.ConfiguredAddr)
	}
	if web.WebListenerExposure(listenerConfig.CurrentAddr) == "network" {
		log.Printf("WARNING: Web Access Basic Auth over plain HTTP can expose passwords; use a TLS reverse proxy before network deployment")
	}
	log.Printf("mudhost listening on %s using db %s", listenerConfig.CurrentAddr, *dbPath)
	log.Printf("open in browser: http://%s", listenURL(listenerConfig.CurrentAddr))
	if err := host.ListenAndServe(); err != nil {
		log.Fatalf("web server failed: %v", err)
	}
}

func versionLine() string {
	return "mudhost " + buildinfo.Version
}

func listenURL(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	if host == "" || host == "0.0.0.0" {
		host = "localhost"
	}
	return net.JoinHostPort(host, port)
}
