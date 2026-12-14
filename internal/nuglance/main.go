package nuglance

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// buildVersion is injected at build/release time via -X; see docs/operations.md.
var buildVersion = ""

// resolveVersion returns the effective version string to display: the
// build-time injected value, or a same-day ".0" fallback when unset.
func resolveVersion() string {
	if buildVersion != "" {
		return buildVersion
	}
	return time.Now().UTC().Format("2006.01.02") + ".0"
}

func Main() int {
	configureLogging()

	options, err := parseCliOptions()
	if err != nil {
		fmt.Println(err)
		return 1
	}

	if options.envFile != "" {
		if err := loadEnvFile(options.envFile); err != nil {
			fmt.Printf("Failed to load env file: %v\n", err)
			return 1
		}
	}

	// Resolve config path with fallback to glance.yml for backward compatibility
	options.configPath = resolveConfigPath(options.configPath)

	switch options.intent {
	case cliIntentVersionPrint:
		fmt.Println(resolveVersion())
	case cliIntentServe:
		// remove in v0.10.0
		if serveUpdateNoticeIfConfigLocationNotMigrated(options.configPath) {
			return 1
		}

		// The HA add-on runs this binary as PID 1 (init: false, run.sh execs it), so it
		// has to handle the Supervisor's SIGTERM itself to stop cleanly with exit code 0.
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		if err := serveApp(ctx, options.configPath); err != nil {
			fmt.Println(err)
			return 1
		}
	case cliIntentConfigValidate:
		contents, _, err := parseYAMLIncludes(options.configPath)
		if err != nil {
			fmt.Printf("Could not parse config file: %v\n", err)
			return 1
		}

		config, err := newConfigFromYAML(contents)
		if err == nil {
			err = prepareCacheDir(config)
		}
		if err != nil {
			fmt.Printf("Config file is invalid: %v\n", err)
			return 1
		}
	case cliIntentConfigPrint:
		contents, _, err := parseYAMLIncludes(options.configPath)
		if err != nil {
			fmt.Printf("Could not parse config file: %v\n", err)
			return 1
		}

		fmt.Println(string(contents))
	case cliIntentSensorsPrint:
		return cliSensorsPrint()
	case cliIntentMountpointInfo:
		return cliMountpointInfo(options.args[1])
	case cliIntentDiagnose:
		runDiagnostic()
	case cliIntentSecretMake:
		key, err := makeAuthSecretKey(AUTH_SECRET_KEY_LENGTH)
		if err != nil {
			fmt.Printf("Failed to make secret key: %v\n", err)
			return 1
		}

		fmt.Println(key)
	case cliIntentPasswordHash:
		password := options.args[1]

		if password == "" {
			fmt.Println("Password cannot be empty")
			return 1
		}

		if len(password) < 12 {
			fmt.Println("Password must be at least 12 characters long")
			return 1
		}

		hashedPassword, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			fmt.Printf("Failed to hash password: %v\n", err)
			return 1
		}

		fmt.Println(string(hashedPassword))
	}

	return 0
}

// resolveConfigPath falls back through the project's previous names -
// dynglance.yml, dynacat.yml, then the original upstream glance.yml - if nuglance.yml
// doesn't exist, for backward compatibility with legacy configurations.
func resolveConfigPath(primaryPath string) string {
	if stat, err := os.Stat(primaryPath); err == nil && !stat.IsDir() && stat.Size() > 0 {
		return primaryPath
	}

	// Only fall back when the primary path ends with nuglance.yml
	if filepath.Base(primaryPath) != "nuglance.yml" {
		return primaryPath
	}

	dir := filepath.Dir(primaryPath)

	legacyNames := []string{"dynglance.yml", "dynacat.yml", "glance.yml"}
	for _, name := range legacyNames {
		legacyPath := filepath.Join(dir, name)
		if stat, err := os.Stat(legacyPath); err == nil && !stat.IsDir() && stat.Size() > 0 {
			slog.Warn(fmt.Sprintf("Using legacy %s config file. Please rename it to nuglance.yml to avoid deprecation issues", name))
			return legacyPath
		}
	}

	return primaryPath
}

func serveApp(ctx context.Context, configPath string) error {
	ingress, err := ingressSettingsFromEnv()
	if err != nil {
		return err
	}
	status := &configLoadStatus{}
	// Set once the watcher runs; Settings calls it after writing ui/pages.yml.
	var reloadFn atomic.Pointer[func()]
	reloadConfig := func() bool {
		if reload := reloadFn.Load(); reload != nil {
			(*reload)()
			return true
		}
		return false
	}

	exitChannel := make(chan struct{})
	var exitErr error
	hadValidConfigOnStartup := false
	inRecovery := false

	// stopServer is set from the server goroutine and read on reload and shutdown.
	var stopServerMu sync.Mutex
	var stopServer func() error
	callStopServer := func() error {
		stopServerMu.Lock()
		defer stopServerMu.Unlock()
		if stopServer == nil {
			return nil
		}
		return stopServer()
	}

	// With Ingress on, a config that can't be loaded at startup is shown on the Ingress
	// page instead of stopping the app; see "Settings" in docs/docs/home-assistant.md.
	enterRecovery := func(cause error, canReload bool) bool {
		status.failed(time.Now(), cause)
		if ingress.port == 0 {
			return false
		}
		if inRecovery {
			return true
		}
		inRecovery = true

		server := recoveryServer(ingress, status, canReload)
		stopServerMu.Lock()
		stopServer = server.Close
		stopServerMu.Unlock()

		slog.Error("Config has errors; showing them on the Home Assistant Ingress page until they are fixed", "error", cause)
		go func() {
			if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				slog.Error("Recovery server stopped", "port", ingress.port, "error", err)
			}
		}()
		return true
	}

	startApp := func(config *config) error {
		app, err := newApplication(config)
		if err != nil {
			return err
		}
		app.ConfigPath = configPath
		app.ingress = ingress
		app.configStatus = status
		app.reloadConfig = reloadConfig

		if err := callStopServer(); err != nil {
			slog.Error("Error while trying to stop server", "error", err)
		}
		inRecovery = false
		status.loaded(time.Now())

		startServer, stop := app.server()
		stopServerMu.Lock()
		stopServer = stop
		stopServerMu.Unlock()

		go func() {
			if err := startServer(); err != nil {
				slog.Error("Failed to start server", "error", err)
			}
		}()
		return nil
	}

	onChange := func(newContents []byte) {
		if hadValidConfigOnStartup {
			slog.Info("Config file changed, reloading")
		}

		config, err := newConfigFromYAML(newContents)
		if err == nil {
			err = startApp(config)
		}
		if err != nil {
			if hadValidConfigOnStartup {
				slog.Error("Config has errors; still serving the previous config", "error", err)
				status.failed(time.Now(), err)
				return
			}
			if !enterRecovery(err, true) {
				slog.Error("Config has errors", "error", err)
				close(exitChannel)
			}
			return
		}

		hadValidConfigOnStartup = true
	}

	onErr := func(err error) {
		slog.Error("Error watching config files", "error", err)
		status.failed(time.Now(), err)
	}

	configContents, configIncludes, err := parseYAMLIncludes(configPath)
	if err != nil {
		err = fmt.Errorf("parsing config: %w", err)
		if !enterRecovery(err, false) {
			return err
		}
	} else {
		stopWatching, reload, err := configFilesWatcher(configPath, configContents, configIncludes, onChange, onErr)
		if err == nil {
			reloadFn.Store(&reload)
			defer stopWatching()
		} else {
			slog.Warn("Error starting file watcher, config file changes will require a manual restart", "error", err)

			config, err := newConfigFromYAML(configContents)
			if err != nil {
				err = fmt.Errorf("validating config file: %w", err)
				if !enterRecovery(err, false) {
					return err
				}
			} else {
				app, err := newApplication(config)
				if err != nil {
					err = fmt.Errorf("creating application: %w", err)
					if !enterRecovery(err, false) {
						return err
					}
				} else {
					app.ConfigPath = configPath
					app.ingress = ingress
					app.configStatus = status
					status.loaded(time.Now())

					startServer, stop := app.server()
					stopServerMu.Lock()
					stopServer = stop
					stopServerMu.Unlock()

					go func() {
						if err := startServer(); err != nil {
							exitErr = fmt.Errorf("starting server: %w", err)
							close(exitChannel)
						}
					}()
				}
			}
		}
	}

	select {
	case <-exitChannel:
		return exitErr
	case <-ctx.Done():
		slog.Info("Shutting down")
		if err := callStopServer(); err != nil {
			slog.Error("Error while trying to stop server", "error", err)
		}
		return nil
	}
}

func serveUpdateNoticeIfConfigLocationNotMigrated(configPath string) bool {
	if !isRunningInsideDockerContainer() {
		return false
	}

	if _, err := os.Stat(configPath); err == nil {
		return false
	}

	// nuglance.yml wasn't mounted to begin with or was incorrectly mounted as a directory
	if stat, err := os.Stat("nuglance.yml"); err != nil || stat.IsDir() {
		return false
	}

	templateFile, _ := templateFS.Open("v0.7-update-notice-page.html")
	bodyContents, _ := io.ReadAll(templateFile)

	fmt.Println("!!! WARNING !!!")
	fmt.Println("The default location of nuglance.yml in the Docker image has changed starting from v0.7.0.")
	fmt.Println("Please see https://github.com/trooperthorn/ha_app_nuglance/blob/main/docs/docs/installation.md#coming-from-glance for more information.")

	mux := http.NewServeMux()
	mux.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.FS(staticFS))))
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte(bodyContents))
	})

	server := http.Server{
		Addr:              ":8080",
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	server.ListenAndServe()

	return true
}
