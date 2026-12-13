// Widget IDs are renumbered on every config reload, so the remembered state is keyed by page, type and title instead.
const storageKeyPrefix = "dynglance-widget-collapsed:";
let listenersAdded = false;

function storageKey(widget) {
    return storageKeyPrefix + pageData.slug + ":" + widget.dataset.collapseKey;
}

function setCollapsed(widget, collapsed) {
    widget.classList.toggle("widget-collapsed", collapsed);
    const toggle = widget.querySelector(":scope > .widget-header > .widget-collapse-toggle");
    if (toggle) toggle.setAttribute("aria-expanded", String(!collapsed));
}

// Live updates replace the header or the whole widget with the server's default state.
// Polling also runs this on the fetched copy, so its outerHTML comparison ignores a saved collapse choice.
export function syncCollapsibleWidgets(root) {
    const widgets = Array.from(root.querySelectorAll(".widget[data-collapsible]"));
    if (root.matches(".widget[data-collapsible]")) widgets.push(root);

    for (const widget of widgets) {
        let stored = null;
        try {
            stored = localStorage.getItem(storageKey(widget));
        } catch (e) {}

        setCollapsed(widget, stored === null ? widget.classList.contains("widget-collapsed") : stored === "1");
    }
}

function handleToggleClick(event) {
    const toggle = event.target.closest(".widget-collapse-toggle");
    if (!toggle) return;

    const widget = toggle.closest(".widget");
    const collapsed = !widget.classList.contains("widget-collapsed");
    setCollapsed(widget, collapsed);

    try {
        localStorage.setItem(storageKey(widget), collapsed ? "1" : "0");
    } catch (e) {}
}

export function setupWidgetCollapse() {
    if (!listenersAdded) {
        listenersAdded = true;
        document.addEventListener("click", handleToggleClick);
        document.addEventListener("dynglance:widget-updated", event => syncCollapsibleWidgets(event.detail.widget));
    }

    syncCollapsibleWidgets(document.documentElement);
}
