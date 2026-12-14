// Settings: edit ui/pages.yml, then follow the reload; list, compare and restore history.
const api = (path) => `${pageData.baseURL}/api/settings/${path}`;

const text = document.getElementById("settings-ui-pages-text");
const result = document.getElementById("settings-ui-pages-result");
const historyTable = document.getElementById("settings-history");
const historyDiff = document.getElementById("settings-history-diff");

let version = "";
let loadedText = "";

function show(target, message, isError) {
    target.textContent = message;
    target.classList.toggle("settings-result-error", Boolean(isError));
}

async function request(path, body) {
    const options = body === undefined
        ? { cache: "no-store" }
        : { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) };
    const response = await fetch(api(path), options);
    let data = {};
    try {
        data = await response.json();
    } catch (e) {
        data = { error: `The app answered ${response.status}.` };
    }
    return { status: response.status, data };
}

async function loadUIPages() {
    const { data } = await request("ui-pages");
    if (data.error) {
        show(result, data.error, true);
        return;
    }
    text.value = data.content;
    loadedText = data.content;
    version = data.version;
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

// The server restarts its listeners on reload, so failed polls are retried.
async function followReload(savedAt) {
    const saved = new Date(savedAt);
    for (let i = 0; i < 20; i++) {
        await sleep(1000);
        try {
            const { data } = await request("status");
            if (data.failedAt && new Date(data.failedAt) >= saved) {
                show(result, `Saved, but the dashboard didn't load it, so the previous version is still showing:\n${data.failure}`, true);
                return;
            }
            if (data.loadedAt && new Date(data.loadedAt) >= saved) {
                show(result, "Saved and applied.");
                return;
            }
        } catch (e) {
            // The app is between servers; try again.
        }
    }
    show(result, "Saved. The dashboard hasn't reloaded yet; check the app's log if it doesn't.");
}

async function save(path, body) {
    show(result, "Saving...");
    try {
        const { data } = await request(path, body);
        if (!data.ok) {
            show(result, data.error, true);
            return;
        }
        if (data.version) version = data.version;
        show(result, data.message);
        window.dispatchEvent(new CustomEvent("settings:saved", { detail: { from: "text" } }));
        await loadHistory();
        if (data.savedAt) await followReload(data.savedAt);
    } catch (e) {
        show(result, `Could not reach the app: ${e.message}`, true);
    }
}

document.getElementById("settings-ui-pages-check").addEventListener("click", async () => {
    show(result, "Checking...");
    try {
        const { data } = await request("ui-pages/check", { content: text.value });
        show(result, data.ok ? data.message : data.error, !data.ok);
    } catch (e) {
        show(result, `Could not reach the app: ${e.message}`, true);
    }
});

document.getElementById("settings-ui-pages-save").addEventListener("click", () => {
    save("ui-pages", { content: text.value, baseVersion: version });
});

document.getElementById("settings-ui-pages-import").addEventListener("change", async (event) => {
    const file = event.target.files[0];
    if (!file) return;
    text.value = await file.text();
    event.target.value = "";
    show(result, `Imported ${file.name} into the editor. Check it, then Save.`);
});

function cell(row, content) {
    const td = document.createElement("td");
    if (content instanceof Node) td.append(content);
    else td.textContent = content;
    row.append(td);
}

function button(label, onClick) {
    const b = document.createElement("button");
    b.type = "button";
    b.textContent = label;
    b.addEventListener("click", onClick);
    return b;
}

async function loadHistory() {
    const { data } = await request("history");
    historyTable.replaceChildren();
    if (data.error) {
        const row = historyTable.insertRow();
        cell(row, data.error);
        return;
    }
    if (data.entries.length === 0) {
        const row = historyTable.insertRow();
        cell(row, "Nothing saved from Settings yet.");
        return;
    }
    for (const entry of data.entries) {
        const row = historyTable.insertRow();
        cell(row, new Date(entry.savedAt).toLocaleString());
        cell(row, entry.savedBy === "before-settings" ? "before the first save" : entry.savedBy);
        const actions = document.createElement("span");
        actions.className = "flex gap-10";
        actions.append(
            button("Compare", async () => {
                const { data: item } = await request(`history/${encodeURIComponent(entry.id)}`);
                show(historyDiff, item.error || item.diff, Boolean(item.error));
            }),
            button("Restore", async () => {
                await save(`history/${encodeURIComponent(entry.id)}/restore`, { baseVersion: version });
                await loadUIPages();
            }),
        );
        cell(row, actions);
    }
}

// The page builder saves the same file; follow it unless the text here was edited.
window.addEventListener("settings:saved", async (event) => {
    if (event.detail.from === "text") return;
    await loadHistory();
    if (text.value === loadedText) {
        await loadUIPages();
    } else {
        show(result, "ui/pages.yml was changed by the page builder. Reload the page to see it; saving this text would be refused.", true);
    }
});

loadUIPages().catch((e) => show(result, `Could not load ui/pages.yml: ${e.message}`, true));
loadHistory().catch((e) => show(historyDiff, `Could not load the history: ${e.message}`, true));
