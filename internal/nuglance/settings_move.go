package nuglance

import (
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// movablePage is a page of nuglance.yml that Move to Settings can take out of it. Index is
// its position in the pages: list.
type movablePage struct {
	Index int    `json:"index"`
	Name  string `json:"name"`
}

type movablePageSource struct {
	movablePage
	page       builderPage
	start, end int // lines of nuglance.yml the page takes, from 0, end excluded
}

type builderMoveRequest struct {
	Index       int    `json:"index"`
	Name        string `json:"name"`
	BaseVersion string `json:"baseVersion"`
}

// movablePageSources lists the pages written directly in the pages: list of nuglance.yml.
// $include inside a page is fine: the builder gets the page with its includes filled in.
// A page-level $include, or a pages: list that isn't a plain block list in nuglance.yml,
// makes none movable, because which lines hold which page is then unclear. It also returns
// the file's text.
func movablePageSources(mainPath string) ([]movablePageSource, []byte, error) {
	raw, err := os.ReadFile(mainPath) // #nosec G304 -- the app's own config path, same trust level as Config Upload
	if err != nil {
		return nil, nil, err
	}
	var rawRoot yaml.Node
	if err := yaml.Unmarshal(raw, &rawRoot); err != nil || rawRoot.Kind == 0 || rawRoot.Content[0].Kind != yaml.MappingNode {
		return nil, raw, nil
	}
	top := rawRoot.Content[0]
	var rawPages *yaml.Node
	blockEnd := -1
	for i := 0; i+1 < len(top.Content); i += 2 {
		if top.Content[i].Value == "pages" {
			rawPages = top.Content[i+1]
			if i+2 < len(top.Content) {
				blockEnd = top.Content[i+2].Line - 1
			}
		}
	}
	if rawPages == nil || rawPages.Kind != yaml.SequenceNode || rawPages.Style&yaml.FlowStyle != 0 {
		return nil, raw, nil
	}
	for _, item := range rawPages.Content {
		if item.Kind != yaml.MappingNode || item.Style&yaml.FlowStyle != 0 || yamlMappingValue(item, "$include") != nil {
			return nil, raw, nil
		}
	}

	expanded, _, _, err := recursiveParseYAMLIncludes(mainPath, nil, 0, os.ReadFile)
	if err != nil {
		return nil, raw, err
	}
	var root yaml.Node
	if err := yaml.Unmarshal(expanded, &root); err != nil || root.Kind == 0 || root.Content[0].Kind != yaml.MappingNode {
		return nil, raw, err
	}
	pages := yamlMappingValue(root.Content[0], "pages")
	if pages == nil || pages.Kind != yaml.SequenceNode || len(pages.Content) != len(rawPages.Content) {
		return nil, raw, nil
	}

	lines := strings.SplitAfter(string(raw), "\n")
	if blockEnd < 0 {
		blockEnd = len(lines)
	} else {
		blockEnd = backOverComments(lines, blockEnd)
	}
	sources := []movablePageSource{}
	for i, pageNode := range pages.Content {
		if usesAnchors(pageNode) {
			continue
		}
		page, err := pageToBuilder(pageNode)
		if err != nil {
			continue
		}
		name := ""
		if n := yamlMappingValue(pageNode, "name"); n != nil {
			name = n.Value
		}
		start := rawPages.Content[i].Line - 1
		if start > 0 && strings.TrimSpace(lines[start-1]) == "-" {
			start--
		}
		end := blockEnd
		if i+1 < len(rawPages.Content) {
			// A comment right above the next page belongs to it.
			end = backOverComments(lines, rawPages.Content[i+1].Line-1)
		}
		sources = append(sources, movablePageSource{movablePage{i, name}, page, start, end})
	}
	return sources, raw, nil
}

func backOverComments(lines []string, end int) int {
	for end > 0 && strings.HasPrefix(strings.TrimSpace(lines[end-1]), "#") {
		end--
	}
	return end
}

// handleSettingsBuilderMove moves one page from nuglance.yml to ui/pages.yml: it adds the page
// to ui/pages.yml, then deletes its lines from nuglance.yml, keeping a .bak copy. Included
// files are left as they are. Both files are checked together before either is written.
func (a *application) handleSettingsBuilderMove(w http.ResponseWriter, r *http.Request, editor *settingsEditor) {
	var req builderMoveRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	uiPath, historyDir, err := a.uiPagesFiles()
	if err != nil {
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: err.Error()})
		return
	}

	settingsSaveMu.Lock()
	defer settingsSaveMu.Unlock()

	current, exists, err := readOptionalFile(uiPath)
	if err != nil {
		slog.Error("Reading ui/pages.yml failed", "error", err)
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: "Could not read ui/pages.yml"})
		return
	}
	currentVersion := contentVersion(current, exists)
	if req.BaseVersion != currentVersion {
		writeSettingsJSON(w, http.StatusConflict, settingsJSONResponse{
			Error:   "ui/pages.yml changed since you opened it. Reload the page and try again.",
			Version: currentVersion,
		})
		return
	}

	sources, raw, err := movablePageSources(a.ConfigPath)
	if err != nil {
		writeSettingsJSON(w, http.StatusUnprocessableEntity, settingsJSONResponse{Error: err.Error(), Version: currentVersion})
		return
	}
	var source *movablePageSource
	for i := range sources {
		if sources[i].Index == req.Index && sources[i].Name == req.Name {
			source = &sources[i]
		}
	}
	if source == nil {
		writeSettingsJSON(w, http.StatusConflict, settingsJSONResponse{
			Error:   "That page isn't one Settings can move, or nuglance.yml changed since you opened Settings. Reload the page and try again.",
			Version: currentVersion,
		})
		return
	}

	uiFile := builderUIFile{}
	if exists {
		if uiFile, err = uiFileToBuilder(current); err != nil {
			writeSettingsJSON(w, http.StatusUnprocessableEntity, settingsJSONResponse{Error: "The page builder can't edit ui/pages.yml: " + err.Error(), Version: currentVersion})
			return
		}
	}
	uiContents, err := builderToUIPages(append(uiFile.Pages, source.page), uiFile.Theme, uiFile.Branding, uiFile.Locale)
	if err != nil {
		writeSettingsJSON(w, http.StatusUnprocessableEntity, settingsJSONResponse{Error: err.Error(), Version: currentVersion})
		return
	}
	lines := strings.SplitAfter(string(raw), "\n")
	mainContents := []byte(strings.Join(lines[:source.start], "") + strings.Join(lines[source.end:], ""))

	if err := a.validateConfigFiles(map[string][]byte{uiPath: uiContents, a.ConfigPath: mainContents}); err != nil {
		writeSettingsJSON(w, http.StatusUnprocessableEntity, settingsJSONResponse{Error: err.Error(), Version: currentVersion})
		return
	}

	// ui/pages.yml first: if nuglance.yml then can't be written, the page shows twice
	// rather than not at all.
	if err := writeUIPagesWithHistory(uiPath, historyDir, current, exists, uiContents, editor.Name, time.Now().UTC()); err != nil {
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: err.Error(), Version: currentVersion})
		return
	}
	newVersion := contentVersion(uiContents, true)
	if err := writeConfigFileWithBackup(a.ConfigPath, mainContents); err != nil {
		slog.Error("Removing a moved page from the config failed", "error", err)
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{
			Error:   "The page is now in Settings, but it couldn't be removed from nuglance.yml, so it shows twice until you delete it there.",
			Version: newVersion,
		})
		return
	}
	slog.Info("Settings moved a page from the config to ui/pages.yml", "user", editor.Name, "user_id", editor.ID, "page", source.Name)

	message := "Moved " + source.Name + " here. nuglance.yml keeps a .bak copy. The dashboard reloads in a moment."
	if a.reloadConfig == nil || !a.reloadConfig() {
		message = "Moved " + source.Name + " here. Restart the app to apply it: it isn't watching its files."
	}
	writeSettingsJSON(w, http.StatusOK, settingsJSONResponse{OK: true, Message: message, Version: newVersion})
}
