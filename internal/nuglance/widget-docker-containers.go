package nuglance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

var dockerContainersWidgetTemplate = mustParseTemplate("docker-containers.html", "widget-base.html")

type dockerContainersWidget struct {
	widgetBase           `yaml:",inline"`
	Frameless            bool                         `yaml:"frameless"`
	HideByDefault        bool                         `yaml:"hide-by-default"`
	RunningOnly          bool                         `yaml:"running-only"`
	Category             string                       `yaml:"category"`
	SockPath             string                       `yaml:"sock-path"`
	Portainer            *dockerPortainerSource       `yaml:"portainer"`
	FormatContainerNames bool                         `yaml:"format-container-names"`
	Containers           dockerContainerList          `yaml:"-"`
	LabelOverrides       map[string]map[string]string `yaml:"containers"`
	defaultTarget        string
}

func (widget *dockerContainersWidget) setDefaultLinkTarget(target string) {
	widget.defaultTarget = target
}

func (widget *dockerContainersWidget) initialize() error {
	widget.withTitle("Docker Containers").withCacheDuration(1 * time.Minute)

	if widget.UpdateInterval == nil {
		interval := updateIntervalField(2 * time.Minute)
		widget.UpdateInterval = &interval
	}

	if *widget.UpdateInterval <= 0 {
		return errors.New("update-interval must be greater than 0")
	}

	if err := widget.validatePortainer(); err != nil {
		return err
	}

	if widget.SockPath == "" && widget.Portainer == nil {
		widget.SockPath = "/var/run/docker.sock"
	}

	return nil
}

func (widget *dockerContainersWidget) update(ctx context.Context) {
	containers, err := fetchDockerContainers(
		widget.source(),
		widget.HideByDefault,
		widget.Category,
		widget.RunningOnly,
		widget.FormatContainerNames,
		widget.LabelOverrides,
	)
	if !widget.canContinueUpdateAfterHandlingErr(err) {
		return
	}

	for i := range containers {
		containers[i].Target = linkTargetFor(containers[i].sameTab, widget.defaultTarget)
	}
	containers.sortByStateIconThenName()
	widget.cacheContainerIcons(containers)
	widget.Containers = containers
}

func (widget *dockerContainersWidget) Render() template.HTML {
	return widget.renderTemplate(widget, dockerContainersWidgetTemplate)
}

func (widget *dockerContainersWidget) cacheContainerIcons(containers dockerContainerList) {
	if widget.Providers == nil {
		return
	}

	for i := range containers {
		containers[i].Icon.prepare(widget.Providers)
	}
}

const (
	dockerContainerLabelHide        = "nuglance.hide"
	dockerContainerLabelName        = "nuglance.name"
	dockerContainerLabelURL         = "nuglance.url"
	dockerContainerLabelDescription = "nuglance.description"
	dockerContainerLabelSameTab     = "nuglance.same-tab"
	dockerContainerLabelIcon        = "nuglance.icon"
	dockerContainerLabelID          = "nuglance.id"
	dockerContainerLabelParent      = "nuglance.parent"
	dockerContainerLabelCategory    = "nuglance.category"
)

const (
	dockerContainerStateIconOK       = "ok"
	dockerContainerStateIconPaused   = "paused"
	dockerContainerStateIconWarn     = "warn"
	dockerContainerStateIconStarting = "starting"
	dockerContainerStateIconOther    = "other"
)

var dockerContainerStateIconPriorities = map[string]int{
	dockerContainerStateIconWarn:     0,
	dockerContainerStateIconStarting: 1,
	dockerContainerStateIconOther:    2,
	dockerContainerStateIconPaused:   3,
	dockerContainerStateIconOK:       4,
}

type dockerContainerJsonResponse struct {
	Names  []string              `json:"Names"`
	Image  string                `json:"Image"`
	State  string                `json:"State"`
	Status string                `json:"Status"`
	Labels dockerContainerLabels `json:"Labels"`
}

type dockerContainerLabels map[string]string

func (l *dockerContainerLabels) getOrDefault(label, def string) string {
	if l == nil {
		return def
	}

	if v, ok := (*l)[label]; ok && v != "" {
		return v
	}

	// If the label is a nuglance key and the label is not found, fall back
	// through the project's previous names (dynglance, dynacat, then the original
	// upstream glance) for backward compatibility with existing user configs.
	if strings.HasPrefix(label, "nuglance.") {
		suffix := strings.TrimPrefix(label, "nuglance.")

		if v, ok := (*l)["dynglance."+suffix]; ok && v != "" {
			return v
		}
		if v, ok := (*l)["dynacat."+suffix]; ok && v != "" {
			return v
		}
		if v, ok := (*l)["glance."+suffix]; ok && v != "" {
			return v
		}
	}

	return def
}

type dockerContainer struct {
	Name        string
	URL         string
	sameTab     *bool // from the same-tab label, nil when it isn't set
	Target      string
	Image       string
	State       string
	StateText   string
	StateIcon   string
	Description string
	Icon        customIconField
	Children    dockerContainerList
}

type dockerContainerList []dockerContainer

func (containers dockerContainerList) sortByStateIconThenName() {
	p := &dockerContainerStateIconPriorities

	sort.SliceStable(containers, func(a, b int) bool {
		if containers[a].StateIcon != containers[b].StateIcon {
			return (*p)[containers[a].StateIcon] < (*p)[containers[b].StateIcon]
		}

		return strings.ToLower(containers[a].Name) < strings.ToLower(containers[b].Name)
	})
}

// The list endpoint reports a running container's health only in its Status text,
// for example "Up 2 hours (unhealthy)" or "Up 5 seconds (health: starting)".
func dockerContainerStateToStateIcon(state, status string) string {
	status = strings.ToLower(status)
	if strings.Contains(status, "(unhealthy)") {
		return dockerContainerStateIconWarn
	}

	switch strings.ToLower(state) {
	case "running":
		if strings.Contains(status, "(health: starting)") {
			return dockerContainerStateIconStarting
		}
		return dockerContainerStateIconOK
	case "paused":
		return dockerContainerStateIconPaused
	case "exited", "dead":
		return dockerContainerStateIconWarn
	default:
		return dockerContainerStateIconOther
	}
}

func optionalBoolLabel(value string) *bool {
	if value == "" {
		return nil
	}
	b := stringToBool(value)
	return &b
}

func fetchDockerContainers(
	source dockerSource,
	hideByDefault bool,
	category string,
	runningOnly bool,
	formatNames bool,
	labelOverrides map[string]map[string]string,
) (dockerContainerList, error) {
	containers, err := fetchDockerContainersFromSource(source, runningOnly, labelOverrides)
	if err != nil {
		return nil, fmt.Errorf("fetching containers: %w", err)
	}

	containers, children := groupDockerContainerChildren(containers, hideByDefault, category)
	dockerContainers := make(dockerContainerList, 0, len(containers))

	for i := range containers {
		container := &containers[i]

		dc := dockerContainer{
			Name:        deriveDockerContainerName(container, formatNames),
			URL:         dockerContainerLinkURL(container.Labels.getOrDefault(dockerContainerLabelURL, "")),
			Description: container.Labels.getOrDefault(dockerContainerLabelDescription, ""),
			sameTab:     optionalBoolLabel(container.Labels.getOrDefault(dockerContainerLabelSameTab, "")),
			Image:       container.Image,
			State:       strings.ToLower(container.State),
			StateText:   strings.ToLower(container.Status),
			Icon:        newCustomIconField(container.Labels.getOrDefault(dockerContainerLabelIcon, "si:docker")),
		}

		if idValue := container.Labels.getOrDefault(dockerContainerLabelID, ""); idValue != "" {
			if children, ok := children[idValue]; ok {
				for i := range children {
					child := &children[i]
					dc.Children = append(dc.Children, dockerContainer{
						Name:      deriveDockerContainerName(child, formatNames),
						StateText: child.Status,
						StateIcon: dockerContainerStateToStateIcon(child.State, child.Status),
					})
				}
			}
		}

		dc.Children.sortByStateIconThenName()

		dc.StateIcon = dockerContainerStateToStateIcon(container.State, container.Status)
		if len(dc.Children) > 0 {
			// Children are sorted worst first; a starting child only matters when the parent is otherwise fine
			switch worst := dc.Children[0].StateIcon; {
			case worst == dockerContainerStateIconWarn:
				dc.StateIcon = dockerContainerStateIconWarn
			case worst == dockerContainerStateIconStarting && dc.StateIcon == dockerContainerStateIconOK:
				dc.StateIcon = dockerContainerStateIconStarting
			}
		}

		dockerContainers = append(dockerContainers, dc)
	}

	return dockerContainers, nil
}

// Labels can be set by whoever controls a container, so only http(s) and relative links are kept.
func dockerContainerLinkURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}

	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}

	switch parsed.Scheme {
	case "http", "https", "":
		return raw
	default:
		return ""
	}
}

func deriveDockerContainerName(container *dockerContainerJsonResponse, formatNames bool) string {
	if v := container.Labels.getOrDefault(dockerContainerLabelName, ""); v != "" {
		return v
	}

	if len(container.Names) == 0 || container.Names[0] == "" {
		return "n/a"
	}

	name := strings.TrimLeft(container.Names[0], "/")

	if formatNames {
		name = strings.ReplaceAll(name, "_", " ")
		name = strings.ReplaceAll(name, "-", " ")

		words := strings.Split(name, " ")
		for i := range words {
			if len(words[i]) > 0 {
				words[i] = strings.ToUpper(words[i][:1]) + words[i][1:]
			}
		}
		name = strings.Join(words, " ")
	}

	return name
}

func groupDockerContainerChildren(
	containers []dockerContainerJsonResponse,
	hideByDefault bool,
	category string,
) (
	[]dockerContainerJsonResponse,
	map[string][]dockerContainerJsonResponse,
) {
	parents := make([]dockerContainerJsonResponse, 0, len(containers))
	children := make(map[string][]dockerContainerJsonResponse)

	for i := range containers {
		container := &containers[i]

		if isDockerContainerHidden(container, hideByDefault) {
			continue
		}

		isParent := container.Labels.getOrDefault(dockerContainerLabelID, "") != ""
		parent := container.Labels.getOrDefault(dockerContainerLabelParent, "")

		if !isParent && parent != "" {
			// Children inherit the category of their parent, so they're not filtered here
			children[parent] = append(children[parent], *container)
			continue
		}

		// We have to filter here instead of using the `filters` parameter of Docker's API
		// because the user may define a category override within their config
		if category != "" && container.Labels.getOrDefault(dockerContainerLabelCategory, "") != category {
			continue
		}

		parents = append(parents, *container)
	}

	return parents, children
}

func isDockerContainerHidden(container *dockerContainerJsonResponse, hideByDefault bool) bool {
	if v := container.Labels.getOrDefault(dockerContainerLabelHide, ""); v != "" {
		return stringToBool(v)
	}

	return hideByDefault
}

func fetchDockerContainersFromSource(
	source dockerSource,
	runningOnly bool,
	labelOverrides map[string]map[string]string,
) ([]dockerContainerJsonResponse, error) {
	client, requestBaseURL, headers, err := source.client()
	if err != nil {
		return nil, err
	}

	fetchAll := ternary(runningOnly, "false", "true")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, "GET", requestBaseURL+"/containers/json?all="+fetchAll, nil)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	for name, values := range headers {
		request.Header[name] = values
	}

	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("sending request to socket: %w", err)
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("non-200 response status: %s", response.Status)
	}

	var containers []dockerContainerJsonResponse
	if err := json.NewDecoder(response.Body).Decode(&containers); err != nil {
		return nil, fmt.Errorf("decoding response: %w", err)
	}

	for i := range containers {
		container := &containers[i]
		name := strings.TrimLeft(itemAtIndexOrDefault(container.Names, 0, ""), "/")

		if name == "" {
			continue
		}

		overrides, ok := labelOverrides[name]
		if !ok {
			continue
		}

		if container.Labels == nil {
			container.Labels = make(dockerContainerLabels)
		}

		for label, value := range overrides {
			container.Labels["nuglance."+label] = value
		}
	}

	return containers, nil
}

// newDockerAPIClient returns a client and base URL for a Docker API source,
// which is either a unix socket path or a tcp://, http:// or https:// address.
func newDockerAPIClient(source string) (*http.Client, string, error) {
	if strings.HasPrefix(source, "tcp://") || strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {
		requestBaseURL, err := dockerContainersRemoteSourceURL(source)
		if err != nil {
			return nil, "", err
		}

		return &http.Client{}, requestBaseURL, nil
	}

	return &http.Client{
		Transport: &http.Transport{
			DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
				return net.Dial("unix", source)
			},
		},
	}, "http://docker", nil
}

func dockerContainersRemoteSourceURL(source string) (string, error) {
	parsed, err := url.Parse(source)
	if err != nil {
		return "", fmt.Errorf("parsing URL: %w", err)
	}

	if parsed.Hostname() == "" {
		return "", errors.New("docker source URL has no host")
	}

	scheme := parsed.Scheme
	if scheme == "tcp" {
		scheme = "http"
	}

	port := parsed.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}

	return scheme + "://" + net.JoinHostPort(parsed.Hostname(), port), nil
}
