package nuglance

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// Settings owns ui/pages.yml and never writes the hand-written config. It stores the text
// exactly as submitted, before ${...} substitution, so secret references stay references in
// the file and in its history. See "Settings" in docs/docs/home-assistant.md.
const (
	settingsMaxBodyBytes  = 1 << 20
	settingsHistoryToKeep = 30
	settingsHistoryLayout = "20060102T150405.000Z"
	uiPagesMissingVersion = "none"
)

var (
	settingsHistoryIDPattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}\.[0-9]{3}Z-[a-z0-9_-]{1,64}$`)
	historyUserUnsafe        = regexp.MustCompile(`[^a-z0-9_-]+`)
)

// settingsSaveMu serializes saves across the application instances a reload creates.
var settingsSaveMu sync.Mutex

type settingsJSONResponse struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
	Version string `json:"version,omitempty"`
	SavedAt string `json:"savedAt,omitempty"`
}

func writeSettingsJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(body)
}

func decodeSettingsJSON(w http.ResponseWriter, r *http.Request, out any) bool {
	if r.Header.Get("Content-Type") != "application/json" {
		writeSettingsJSON(w, http.StatusUnsupportedMediaType, settingsJSONResponse{Error: "Expected a JSON body"})
		return false
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, settingsMaxBodyBytes))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(out); err != nil {
		writeSettingsJSON(w, http.StatusBadRequest, settingsJSONResponse{Error: "The request could not be read; is the file larger than 1 MiB?"})
		return false
	}
	return true
}

func (a *application) SettingsHistoryToKeep() int {
	return settingsHistoryToKeep
}

func contentVersion(contents []byte, exists bool) string {
	if !exists {
		return uiPagesMissingVersion
	}
	sum := sha256.Sum256(contents)
	return hex.EncodeToString(sum[:])
}

func (a *application) uiPagesFiles() (path string, historyDir string, err error) {
	if a.ConfigPath == "" {
		return "", "", errors.New("the app does not know its config path")
	}
	path, err = uiPagesPath(a.ConfigPath)
	if err != nil {
		return "", "", err
	}
	return path, filepath.Join(filepath.Dir(path), ".history"), nil
}

func readOptionalFile(path string) ([]byte, bool, error) {
	contents, err := os.ReadFile(path) // #nosec G304 G703 -- path is ui/pages.yml next to the config, or a history file whose name matched settingsHistoryIDPattern
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	return contents, err == nil, err
}

type uiPagesResponse struct {
	Content string `json:"content"`
	Version string `json:"version"`
	Path    string `json:"path"`
}

func (a *application) handleSettingsUIPagesGet(w http.ResponseWriter, _ *http.Request, _ *settingsEditor) {
	path, _, err := a.uiPagesFiles()
	if err != nil {
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: err.Error()})
		return
	}
	contents, exists, err := readOptionalFile(path)
	if err != nil {
		slog.Error("Reading ui/pages.yml failed", "error", err)
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: "Could not read ui/pages.yml"})
		return
	}
	writeSettingsJSON(w, http.StatusOK, uiPagesResponse{Content: string(contents), Version: contentVersion(contents, exists), Path: path})
}

type uiPagesCheckRequest struct {
	Content string `json:"content"`
}

func (a *application) handleSettingsUIPagesCheck(w http.ResponseWriter, r *http.Request, _ *settingsEditor) {
	var req uiPagesCheckRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	path, _, err := a.uiPagesFiles()
	if err != nil {
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: err.Error()})
		return
	}
	if err := a.validateConfigUpload(path, []byte(req.Content)); err != nil {
		writeSettingsJSON(w, http.StatusOK, settingsJSONResponse{Error: err.Error()})
		return
	}
	writeSettingsJSON(w, http.StatusOK, settingsJSONResponse{OK: true, Message: "No problems found."})
}

type uiPagesSaveRequest struct {
	Content     string `json:"content"`
	BaseVersion string `json:"baseVersion"`
}

func (a *application) handleSettingsUIPagesSave(w http.ResponseWriter, r *http.Request, editor *settingsEditor) {
	var req uiPagesSaveRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	a.saveUIPages(w, editor, []byte(req.Content), req.BaseVersion, "save")
}

type settingsRestoreRequest struct {
	BaseVersion string `json:"baseVersion"`
}

func (a *application) handleSettingsHistoryRestore(w http.ResponseWriter, r *http.Request, editor *settingsEditor) {
	var req settingsRestoreRequest
	if !decodeSettingsJSON(w, r, &req) {
		return
	}
	contents, ok := a.readHistoryEntry(w, r.PathValue("id"))
	if !ok {
		return
	}
	a.saveUIPages(w, editor, contents, req.BaseVersion, "restore "+r.PathValue("id"))
}

// saveUIPages checks the whole config as it would be with contents in ui/pages.yml, refuses
// if the file changed since the editor loaded it, writes it atomically, records a history
// entry and asks the watcher to reload.
func (a *application) saveUIPages(w http.ResponseWriter, editor *settingsEditor, contents []byte, baseVersion, action string) {
	path, historyDir, err := a.uiPagesFiles()
	if err != nil {
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: err.Error()})
		return
	}

	settingsSaveMu.Lock()
	defer settingsSaveMu.Unlock()

	current, exists, err := readOptionalFile(path)
	if err != nil {
		slog.Error("Reading ui/pages.yml failed", "error", err)
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: "Could not read ui/pages.yml"})
		return
	}
	currentVersion := contentVersion(current, exists)
	if baseVersion != currentVersion {
		writeSettingsJSON(w, http.StatusConflict, settingsJSONResponse{
			Error:   "ui/pages.yml changed since you opened it. Reload the page to see the current version; your text is still in the editor.",
			Version: currentVersion,
		})
		return
	}
	if exists && string(current) == string(contents) {
		writeSettingsJSON(w, http.StatusOK, settingsJSONResponse{OK: true, Message: "Nothing changed.", Version: currentVersion})
		return
	}

	if err := a.validateConfigUpload(path, contents); err != nil {
		writeSettingsJSON(w, http.StatusUnprocessableEntity, settingsJSONResponse{Error: err.Error(), Version: currentVersion})
		return
	}

	now := time.Now().UTC()
	if err := writeUIPagesWithHistory(path, historyDir, current, exists, contents, editor.Name, now); err != nil {
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: err.Error()})
		return
	}

	slog.Info("Settings saved ui/pages.yml", "user", editor.Name, "user_id", editor.ID, "action", action, "bytes", len(contents))

	message := "Saved. The dashboard reloads in a moment."
	if a.reloadConfig == nil || !a.reloadConfig() {
		message = "Saved. Restart the app to apply it: it isn't watching its files."
	}
	writeSettingsJSON(w, http.StatusOK, settingsJSONResponse{
		OK:      true,
		Message: message,
		Version: contentVersion(contents, true),
		SavedAt: now.Format(time.RFC3339Nano),
	})
}

// writeUIPagesWithHistory writes ui/pages.yml and records it in the history folder. The
// first save also keeps what was there before, so it can be restored. The error is for the user.
func writeUIPagesWithHistory(path, historyDir string, current []byte, exists bool, contents []byte, editorName string, now time.Time) error {
	if err := os.MkdirAll(historyDir, 0o750); err != nil {
		slog.Error("Creating the Settings history folder failed", "error", err)
		return errors.New("Could not create " + historyDir)
	}
	if exists {
		if entries, _ := listHistoryEntries(historyDir); len(entries) == 0 {
			if err := writeHistoryEntry(historyDir, now.Add(-time.Millisecond), "before-settings", current); err != nil {
				slog.Error("Writing a Settings history entry failed", "error", err)
			}
		}
	}

	if err := writeFileAtomically(path, contents); err != nil {
		slog.Error("Writing ui/pages.yml failed", "error", err)
		return errors.New("Could not write ui/pages.yml")
	}
	if err := writeHistoryEntry(historyDir, now, editorName, contents); err != nil {
		slog.Error("Writing a Settings history entry failed", "error", err)
	}
	pruneHistory(historyDir, settingsHistoryToKeep)
	return nil
}

// writeFileAtomically renames a fully written temp file over path, so the watcher never
// reads a half-written file.
func writeFileAtomically(path string, contents []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tempPath := filepath.Join(filepath.Dir(path), "."+filepath.Base(path)+".tmp")
	if err := os.WriteFile(tempPath, contents, 0o600); err != nil {
		return err
	}
	defer os.Remove(tempPath)
	return os.Rename(tempPath, path)
}

type settingsHistoryEntry struct {
	ID      string `json:"id"`
	SavedAt string `json:"savedAt"`
	SavedBy string `json:"savedBy"`
}

func writeHistoryEntry(dir string, at time.Time, user string, contents []byte) error {
	user = strings.Trim(historyUserUnsafe.ReplaceAllString(strings.ToLower(user), "-"), "-")
	if user == "" {
		user = "unknown"
	}
	if len(user) > 64 {
		user = user[:64]
	}
	// Two saves within a millisecond would share a name; step forward instead of overwriting.
	for range 1000 {
		name := at.UTC().Format(settingsHistoryLayout) + "-" + user + ".yml"
		file, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // #nosec G304 G703 -- dir is ui/.history next to the config; name is a timestamp and a user name reduced to [a-z0-9_-]
		if errors.Is(err, os.ErrExist) {
			at = at.Add(time.Millisecond)
			continue
		}
		if err != nil {
			return err
		}
		if _, err := file.Write(contents); err != nil {
			file.Close()
			return err
		}
		return file.Close()
	}
	return errors.New("no free history file name")
}

// listHistoryEntries returns history entries, newest first.
func listHistoryEntries(dir string) ([]settingsHistoryEntry, error) {
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var entries []settingsHistoryEntry
	for _, file := range files {
		id, isYAML := strings.CutSuffix(file.Name(), ".yml")
		if file.IsDir() || !isYAML || !settingsHistoryIDPattern.MatchString(id) {
			continue
		}
		stamp, user, _ := strings.Cut(id, "Z-")
		savedAt, err := time.Parse(settingsHistoryLayout, stamp+"Z")
		if err != nil {
			continue
		}
		entries = append(entries, settingsHistoryEntry{ID: id, SavedAt: savedAt.Format(time.RFC3339Nano), SavedBy: user})
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID > entries[j].ID })
	return entries, nil
}

func pruneHistory(dir string, keep int) {
	entries, err := listHistoryEntries(dir)
	if err != nil || len(entries) <= keep {
		return
	}
	for _, entry := range entries[keep:] {
		os.Remove(filepath.Join(dir, entry.ID+".yml"))
	}
}

func (a *application) handleSettingsHistoryList(w http.ResponseWriter, _ *http.Request, _ *settingsEditor) {
	_, historyDir, err := a.uiPagesFiles()
	if err != nil {
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: err.Error()})
		return
	}
	entries, err := listHistoryEntries(historyDir)
	if err != nil {
		slog.Error("Listing the Settings history failed", "error", err)
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: "Could not list the history"})
		return
	}
	if entries == nil {
		entries = []settingsHistoryEntry{}
	}
	writeSettingsJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func (a *application) readHistoryEntry(w http.ResponseWriter, id string) ([]byte, bool) {
	_, historyDir, err := a.uiPagesFiles()
	if err != nil {
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: err.Error()})
		return nil, false
	}
	if !settingsHistoryIDPattern.MatchString(id) {
		writeSettingsJSON(w, http.StatusNotFound, settingsJSONResponse{Error: "No such history entry"})
		return nil, false
	}
	contents, exists, err := readOptionalFile(filepath.Join(historyDir, id+".yml"))
	if err != nil || !exists {
		writeSettingsJSON(w, http.StatusNotFound, settingsJSONResponse{Error: "No such history entry"})
		return nil, false
	}
	return contents, true
}

func (a *application) handleSettingsHistoryEntry(w http.ResponseWriter, r *http.Request, _ *settingsEditor) {
	contents, ok := a.readHistoryEntry(w, r.PathValue("id"))
	if !ok {
		return
	}
	path, _, _ := a.uiPagesFiles()
	current, _, err := readOptionalFile(path)
	if err != nil {
		writeSettingsJSON(w, http.StatusInternalServerError, settingsJSONResponse{Error: "Could not read ui/pages.yml"})
		return
	}
	writeSettingsJSON(w, http.StatusOK, map[string]any{
		"content": string(contents),
		"diff":    lineDiff(string(current), string(contents)),
	})
}

func (a *application) handleSettingsStatusJSON(w http.ResponseWriter, _ *http.Request, _ *settingsEditor) {
	view := a.configStatus.view()
	formatted := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339Nano)
	}
	writeSettingsJSON(w, http.StatusOK, map[string]string{
		"loadedAt": formatted(view.LoadedAt),
		"failedAt": formatted(view.FailedAt),
		"failure":  view.Failure,
	})
}

// lineDiff lists the lines that turn from into to, each prefixed with "  ", "- " or "+ ".
// History entries are small; very large pairs are not compared.
func lineDiff(from, to string) string {
	a, b := strings.Split(from, "\n"), strings.Split(to, "\n")
	if len(a)*len(b) > 4_000_000 {
		return "(too large to compare)"
	}

	// lcs[i][j] is the longest common subsequence of a[i:] and b[j:].
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}

	var out strings.Builder
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			fmt.Fprintf(&out, "  %s\n", a[i])
			i++
			j++
		case j < len(b) && (i == len(a) || lcs[i][j+1] >= lcs[i+1][j]):
			fmt.Fprintf(&out, "+ %s\n", b[j])
			j++
		default:
			fmt.Fprintf(&out, "- %s\n", a[i])
			i++
		}
	}
	return out.String()
}
