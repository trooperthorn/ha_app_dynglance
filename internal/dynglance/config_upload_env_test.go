package dynglance

import "testing"

const uploadEnvTestPages = `pages:
  - name: Home
    columns:
      - size: full
        widgets: []
`

// The Home Assistant app passes its Config Upload options through the environment instead of
// writing a config-upload: block into dynglance.yml. A section in the file still wins.
func TestConfigUploadFromTheAppOptions(t *testing.T) {
	t.Setenv("CONFIG_UPLOAD_ENABLED", "true")
	t.Setenv("CONFIG_UPLOAD_PASSWORD", "a-long-enough-passphrase")

	cfg, err := newConfigFromYAML([]byte(uploadEnvTestPages))
	if err != nil {
		t.Fatal(err)
	}
	app, err := newApplication(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !app.ConfigUploadEnabled {
		t.Error("Config Upload not enabled from the app options")
	}

	cfg, err = newConfigFromYAML([]byte(uploadEnvTestPages + "config-upload:\n  enabled: true\n  password: my-own-passphrase\n"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ConfigUpload.Password != "my-own-passphrase" {
		t.Errorf("password = %q; the file's section should take precedence", cfg.ConfigUpload.Password)
	}

	t.Setenv("CONFIG_UPLOAD_ENABLED", "false")
	cfg, err = newConfigFromYAML([]byte(uploadEnvTestPages))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ConfigUpload.Enabled {
		t.Error("enabled while the app option is off")
	}
}
