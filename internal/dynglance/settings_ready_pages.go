package dynglance

import (
	_ "embed"
	"fmt"
	"sync"
)

// Ready-made pages that the page builder can insert. They are edited and saved like any other
// page; see "Settings" in docs/docs/home-assistant.md.
//
//go:embed ready-pages.yml
var readyPagesYAML []byte

var readyPageDescriptions = map[string]string{
	"Apps":    "Home Assistant's status and links to app pages. Replace the links with your own apps.",
	"Media":   "What's playing and recently added on Jellyfin, and qBittorrent. Fill in the addresses and a token or password.",
	"Network": "Pi-hole statistics, a router monitor and a speed test. Fill in your addresses.",
}

type readyPage struct {
	Name        string      `json:"name"`
	Description string      `json:"description"`
	Page        builderPage `json:"page"`
}

var readyPages = sync.OnceValues(func() ([]readyPage, error) {
	pages, err := uiPagesToBuilder(readyPagesYAML)
	if err != nil {
		return nil, fmt.Errorf("ready-pages.yml: %w", err)
	}
	ready := make([]readyPage, len(pages))
	for i, page := range pages {
		name := ""
		for _, field := range page.Fields {
			if field.K == "name" && field.V.S != nil {
				name = *field.V.S
			}
		}
		ready[i] = readyPage{Name: name, Description: readyPageDescriptions[name], Page: page}
	}
	return ready, nil
})
