package dynglance

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// dockerPortainerSource reads containers through Portainer, which forwards Docker API calls
// for an environment under /api/endpoints/<id>/docker with the same answers as Docker.
type dockerPortainerSource struct {
	URL         string `yaml:"url"`
	APIKey      string `yaml:"api-key"`
	Environment int    `yaml:"environment"`
}

func (p *dockerPortainerSource) validate() error {
	parsed, err := url.Parse(p.URL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return errors.New("portainer url must be an http(s) url, for example http://portainer:9000")
	}
	if p.APIKey == "" {
		return errors.New("portainer api-key is required")
	}
	if p.Environment <= 0 {
		return errors.New("portainer environment is required: the environment ID from Portainer")
	}
	return nil
}

// dockerSource is where the docker-containers widget reads from: a socket or Docker address, or Portainer.
type dockerSource struct {
	Address   string
	Portainer *dockerPortainerSource
}

func (s dockerSource) client() (*http.Client, string, http.Header, error) {
	if s.Portainer == nil {
		client, baseURL, err := newDockerAPIClient(s.Address)
		return client, baseURL, nil, err
	}
	baseURL := strings.TrimRight(s.Portainer.URL, "/") + "/api/endpoints/" + strconv.Itoa(s.Portainer.Environment) + "/docker"
	return &http.Client{}, baseURL, http.Header{"X-Api-Key": {s.Portainer.APIKey}}, nil
}

func (widget *dockerContainersWidget) source() dockerSource {
	return dockerSource{Address: widget.SockPath, Portainer: widget.Portainer}
}

func (widget *dockerContainersWidget) validatePortainer() error {
	if widget.Portainer == nil {
		return nil
	}
	if widget.SockPath != "" {
		return fmt.Errorf("set either sock-path or portainer, not both")
	}
	return widget.Portainer.validate()
}
