// Quick launch: a dialog that filters pages, bookmarks, monitored sites and containers as you
// type. The list comes from /api/quick-launch, which only includes pages the user may open.
const KIND_LABELS = { page: "Page", bookmark: "Bookmark", site: "Site", container: "Container" };

let dialog = null;
let input = null;
let list = null;
let items = [];
let shown = [];
let selected = 0;

function el(tag, className, text) {
    const node = document.createElement(tag);
    if (className) node.className = className;
    if (text) node.textContent = text;
    return node;
}

function build() {
    dialog = el("dialog", "quick-launch");
    dialog.setAttribute("aria-label", "Quick launch");

    input = el("input", "quick-launch-input");
    input.type = "search";
    input.placeholder = "Go to a page, bookmark, site or container";
    input.autocomplete = "off";
    input.spellcheck = false;
    input.setAttribute("role", "combobox");
    input.setAttribute("aria-controls", "quick-launch-results");
    input.setAttribute("aria-expanded", "true");

    list = el("ul", "quick-launch-results");
    list.id = "quick-launch-results";
    list.setAttribute("role", "listbox");

    const hint = el("div", "quick-launch-hint color-subdue size-h6", "↑ ↓ to choose, Enter to open, Esc to close");
    dialog.append(input, list, hint);
    document.body.append(dialog);

    input.addEventListener("input", () => { selected = 0; render(); });
    input.addEventListener("keydown", (event) => {
        if (event.key === "ArrowDown" || event.key === "ArrowUp") {
            event.preventDefault();
            if (!shown.length) return;
            selected = (selected + (event.key === "ArrowDown" ? 1 : -1) + shown.length) % shown.length;
            render();
        } else if (event.key === "Enter") {
            event.preventDefault();
            if (shown[selected]) go(shown[selected], event.ctrlKey || event.metaKey);
        }
    });
    // A click on the backdrop lands on the dialog itself.
    dialog.addEventListener("click", (event) => { if (event.target === dialog) dialog.close(); });
}

// Every word must appear; titles that start with the query come first, then title matches.
function filter(query) {
    const words = query.toLowerCase().split(/\s+/).filter(Boolean);
    if (!words.length) return items.filter((item) => item.kind === "page").slice(0, 50);

    const scored = [];
    for (const item of items) {
        const title = item.title.toLowerCase();
        const haystack = `${title} ${(item.detail || "").toLowerCase()} ${(item.page || "").toLowerCase()} ${item.kind}`;
        if (!words.every((word) => haystack.includes(word))) continue;
        const q = words.join(" ");
        const score = title.startsWith(q) ? 0 : title.includes(q) ? 1 : words.every((w) => title.includes(w)) ? 2 : 3;
        scored.push([score, item]);
    }
    scored.sort((a, b) => a[0] - b[0] || a[1].title.localeCompare(b[1].title));
    return scored.slice(0, 50).map(([, item]) => item);
}

function render() {
    shown = filter(input.value);
    list.replaceChildren();
    if (!shown.length) {
        list.append(el("li", "quick-launch-empty color-subdue", items.length ? "Nothing matches." : "Nothing to open yet."));
        input.removeAttribute("aria-activedescendant");
        return;
    }
    shown.forEach((item, i) => {
        const row = el("li", "quick-launch-item" + (i === selected ? " quick-launch-selected" : ""));
        row.id = `quick-launch-item-${i}`;
        row.setAttribute("role", "option");
        row.setAttribute("aria-selected", String(i === selected));
        if (item.icon) {
            const icon = el("img", "quick-launch-icon" + (item.invert ? " flat-icon" : ""));
            icon.src = item.icon;
            icon.alt = "";
            row.append(icon);
        } else {
            row.append(el("span", "quick-launch-icon"));
        }
        const text = el("div", "quick-launch-text");
        text.append(el("div", "quick-launch-title color-highlight", item.title));
        const detail = [item.detail, item.page && item.kind !== "page" ? `on ${item.page}` : ""].filter(Boolean).join(" · ");
        if (detail) text.append(el("div", "quick-launch-detail size-h6 color-subdue", detail));
        row.append(text, el("span", "quick-launch-kind size-h6 color-subdue", KIND_LABELS[item.kind] || item.kind));
        row.addEventListener("click", (event) => go(item, event.ctrlKey || event.metaKey));
        row.addEventListener("mousemove", () => {
            if (selected !== i) { selected = i; render(); }
        });
        list.append(row);
    });
    input.setAttribute("aria-activedescendant", `quick-launch-item-${selected}`);
    list.children[selected]?.scrollIntoView({ block: "nearest" });
}

function go(item, forceNewTab) {
    dialog.close();
    if (item.newTab || forceNewTab) {
        window.open(item.url, "_blank", "noopener");
    } else {
        window.location.href = item.url;
    }
}

export default async function open() {
    if (!dialog) build();
    if (dialog.open) return;
    input.value = "";
    selected = 0;
    dialog.showModal();
    input.focus();
    render();
    try {
        const response = await fetch(`${pageData.baseURL}/api/quick-launch`, { cache: "no-store" });
        if (!response.ok) throw new Error(String(response.status));
        items = await response.json();
    } catch (e) {
        items = [];
    }
    if (dialog.open) render();
}
