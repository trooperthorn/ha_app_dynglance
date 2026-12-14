// Page builder for ui/pages.yml. Pages, columns, widgets, theme, branding and locale are ordered lists of
// {k, v} options; v is {s, t} for one value, {l} for a list of text, or {y} for YAML text.
// Options without a form are kept as they are.
const api = (path) => `${pageData.baseURL}/api/settings/${path}`;
const $ = (id) => document.getElementById(id);

const state = {
    pages: [],
    theme: [],
    branding: [],
    locale: [],
    siteData: {}, // the last load, for the hand-written options listed above the site forms
    version: "",
    schemas: null,
    secrets: [],
    readyPages: [],
    recipes: [],
    recipeForm: null, // {column, recipe} while a ready-made widget is being filled in
    appsForm: null, // {column, apps, error} while Home Assistant apps are being picked
    copyablePages: [],
    movablePages: [],
    page: 0,
    editing: null, // {column, widget}
    dirty: false,
};

function el(tag, attrs = {}, ...children) {
    const node = document.createElement(tag);
    for (const [key, value] of Object.entries(attrs)) {
        if (key === "class") node.className = value;
        else if (key.startsWith("on")) node.addEventListener(key.slice(2), value);
        else if (value !== undefined && value !== null) node.setAttribute(key, value);
    }
    for (const child of children) {
        if (child !== null && child !== undefined) node.append(child);
    }
    return node;
}

function show(message, isError) {
    const result = $("builder-result");
    result.textContent = message;
    result.classList.toggle("settings-result-error", Boolean(isError));
}

function markDirty() {
    state.dirty = true;
    $("builder-dirty").textContent = "Unsaved changes";
}

function getValue(fields, key) {
    const field = fields.find((f) => f.k === key);
    return field ? field.v : null;
}

function setValue(fields, key, value) {
    const index = fields.findIndex((f) => f.k === key);
    if (value === null) {
        if (index >= 0) fields.splice(index, 1);
    } else if (index >= 0) {
        fields[index].v = value;
    } else {
        fields.push({ k: key, v: value });
    }
    markDirty();
}

const text = (value) => (value === "" ? null : { s: value, t: "str" });

function controlFor(field, value, onChange) {
    const id = `builder-field-${Math.random().toString(36).slice(2)}`;
    const shape = value ? (value.y !== undefined ? "yaml" : value.l !== undefined ? "list" : "scalar") : null;
    let kind = field.kind;
    // A value the form can't show as its usual control is edited as YAML.
    if (shape === "yaml" && kind !== "yaml") kind = "yaml";
    if (shape === "list" && kind !== "list" && kind !== "yaml") kind = "list";

    const scalar = value && value.s !== undefined ? value.s : "";
    let control;

    switch (kind) {
    case "bool": {
        control = el("select", { id },
            el("option", { value: "" }, "(default)"),
            el("option", { value: "true" }, "yes"),
            el("option", { value: "false" }, "no"));
        control.value = scalar === "true" || scalar === "false" ? scalar : "";
        control.addEventListener("change", () => onChange(control.value === "" ? null : { s: control.value, t: "bool" }));
        break;
    }
    case "select": {
        control = el("select", { id }, el("option", { value: "" }, "(default)"),
            ...field.options.map((option) => el("option", { value: option }, option)));
        if (scalar && !field.options.includes(scalar)) control.append(el("option", { value: scalar }, scalar));
        control.value = scalar;
        control.addEventListener("change", () => onChange(text(control.value)));
        break;
    }
    case "number": {
        control = el("input", { id, type: "text", inputmode: "decimal", value: scalar });
        control.addEventListener("input", () => {
            const v = control.value.trim();
            onChange(v === "" ? null : { s: v, t: /^-?\d+$/.test(v) ? "int" : "float" });
        });
        break;
    }
    case "list": {
        control = el("textarea", { id, rows: 3, class: "builder-code" });
        control.value = value && value.l ? value.l.join("\n") : scalar;
        control.addEventListener("input", () => {
            const lines = control.value.split("\n").map((l) => l.trim()).filter(Boolean);
            onChange(lines.length ? { l: lines } : null);
        });
        break;
    }
    case "yaml": {
        control = el("textarea", { id, rows: 6, class: "builder-code", spellcheck: "false" });
        control.value = value ? (value.y !== undefined ? value.y : scalar) : "";
        control.addEventListener("input", () => onChange(control.value.trim() === "" ? null : { y: control.value }));
        break;
    }
    case "textarea": {
        control = el("textarea", { id, rows: 6, class: "builder-code", spellcheck: "false" });
        control.value = scalar;
        control.addEventListener("input", () => onChange(text(control.value)));
        break;
    }
    default: {
        control = el("input", { id, type: "text", value: scalar, spellcheck: "false" });
        control.addEventListener("input", () => onChange(text(control.value)));
    }
    }

    const row = el("div", { class: "builder-field" }, el("label", { for: id }, field.key), control);
    if (field.kind === "secret" && kind !== "yaml") {
        const picker = el("select", { "aria-label": `Use a secret for ${field.key}` },
            el("option", { value: "" }, state.secrets.length ? "Use a secret..." : "No secrets set"),
            ...state.secrets.map((name) => el("option", { value: name }, name)));
        picker.addEventListener("change", () => {
            if (!picker.value) return;
            control.value = "${secret:" + picker.value + "}";
            onChange(text(control.value));
            picker.value = "";
        });
        row.append(picker);
    }
    return row;
}

function renderFields(container, fields, schema, skip = []) {
    const known = new Set(schema.map((f) => f.key).concat(skip));
    const own = schema.filter((f) => !f.common);
    const common = schema.filter((f) => f.common);
    const field = (f) => controlFor(f, getValue(fields, f.key), (v) => { setValue(fields, f.key, v); refreshLabels(); });

    container.append(...own.map(field));
    if (common.length) {
        container.append(el("details", { class: "builder-common" },
            el("summary", {}, "Options every widget has"), ...common.map(field)));
    }

    const others = fields.filter((f) => !known.has(f.k));
    if (others.length) {
        container.append(el("p", { class: "color-subdue" }, "Other options in the file:"));
        for (const other of others) {
            const kind = other.v.y !== undefined ? "yaml" : other.v.l !== undefined ? "list" : "text";
            container.append(controlFor({ key: other.k, kind }, other.v, (v) => setValue(fields, other.k, v)));
        }
    }
}

function scalarOf(fields, key) {
    const v = getValue(fields, key);
    return v && v.s !== undefined ? v.s : "";
}

function widgetLabel(widget) {
    const type = scalarOf(widget.fields, "type") || "(no type)";
    const title = scalarOf(widget.fields, "title");
    return title ? `${type}: ${title}` : type;
}

function move(list, from, to) {
    if (to < 0 || to >= list.length) return;
    list.splice(to, 0, list.splice(from, 1)[0]);
    markDirty();
}

function currentPage() {
    return state.pages[state.page];
}

// The general, theme and branding forms don't depend on the selected page, so they are drawn only
// on load and when Home Assistant's settings are filled in.
function renderSiteForms(data) {
    const locale = $("builder-locale-form");
    const theme = $("builder-theme-form");
    const branding = $("builder-branding-form");
    locale.replaceChildren();
    theme.replaceChildren();
    branding.replaceChildren();
    renderFields(locale, state.locale, state.schemas.locale);
    renderFields(theme, state.theme, state.schemas.theme);
    renderFields(branding, state.branding, state.schemas.branding);

    const main = [
        ...(data.mainLocale || []).map((key) => `locale: ${key}`),
        ...(data.mainTheme || []).map((key) => `theme: ${key}`),
        ...(data.mainBranding || []).map((key) => `branding: ${key}`),
    ];
    $("builder-site-main").textContent = main.length
        ? `Set in your hand-written config, which wins over these forms: ${main.join(", ")}.`
        : "";
}

function render() {
    const hasPages = state.pages.length > 0;
    const select = $("builder-page-select");
    select.replaceChildren(...state.pages.map((page, i) => el("option", { value: i }, scalarOf(page.fields, "name") || `Page ${i + 1}`)));
    select.value = String(state.page);
    for (const id of ["builder-page-select", "builder-page-up", "builder-page-down", "builder-page-remove"]) {
        $(id).disabled = !hasPages;
    }

    const form = $("builder-page-form");
    const columns = $("builder-columns");
    form.replaceChildren();
    columns.replaceChildren();
    if (!hasPages) {
        form.append(el("p", { class: "color-subdue" }, "No pages here yet. Add one to start."));
        renderEditor();
        return;
    }

    const page = currentPage();
    renderFields(form, page.fields, state.schemas.page, ["columns"]);

    page.columns.forEach((column, c) => {
        const size = controlFor(state.schemas.column[0], getValue(column.fields, "size"), (v) => setValue(column.fields, "size", v));
        const list = el("ol", { class: "builder-widgets" });
        dropTarget(list, () => [c, column.widgets.length]);
        column.widgets.forEach((widget, w) => {
            const isEditing = state.editing && state.editing.column === c && state.editing.widget === w;
            const item = el("li", { class: isEditing ? "builder-widget-current" : "", draggable: "true" });
            item.addEventListener("dragstart", (event) => {
                dragging = { column: c, widget: w };
                event.dataTransfer.effectAllowed = "move";
                event.dataTransfer.setData("text/plain", widgetLabel(widget));
                item.classList.add("builder-dragging");
            });
            item.addEventListener("dragend", () => { dragging = null; clearDropMarks(); });
            dropTarget(item, (event) => [c, isLowerHalf(item, event) ? w + 1 : w], (event) =>
                item.classList.add(isLowerHalf(item, event) ? "builder-drop-after" : "builder-drop-before"));
            item.append(
                el("span", { class: "builder-widget-label", "data-column": c, "data-widget": w }, widgetLabel(widget)),
                el("span", { class: "builder-buttons" },
                    el("button", { type: "button", title: "Edit", onclick: () => { state.editing = { column: c, widget: w }; render(); } }, "Edit"),
                    el("button", { type: "button", title: "Move up", "aria-label": "Move up", onclick: () => { move(column.widgets, w, w - 1); state.editing = null; render(); } }, "↑"),
                    el("button", { type: "button", title: "Move down", "aria-label": "Move down", onclick: () => { move(column.widgets, w, w + 1); state.editing = null; render(); } }, "↓"),
                    el("button", { type: "button", title: "Move to the previous column", "aria-label": "Move to the previous column", onclick: () => moveWidgetToColumn(c, w, c - 1) }, "←"),
                    el("button", { type: "button", title: "Move to the next column", "aria-label": "Move to the next column", onclick: () => moveWidgetToColumn(c, w, c + 1) }, "→"),
                    el("button", { type: "button", title: "Remove", "aria-label": "Remove", onclick: () => {
                        if (!confirm(`Remove ${widgetLabel(widget)}?`)) return;
                        column.widgets.splice(w, 1); state.editing = null; markDirty(); render();
                    } }, "×")));
            list.append(item);
        });

        const typeSelect = el("select", { "aria-label": "Widget type" }, ...state.schemas.types.map((t) => el("option", { value: t }, t)));
        columns.append(el("div", { class: "builder-column widget-content-frame" },
            el("div", { class: "builder-column-header" },
                el("strong", {}, `Column ${c + 1}`),
                el("span", { class: "builder-buttons" },
                    el("button", { type: "button", title: "Move left", "aria-label": "Move column left", onclick: () => { move(page.columns, c, c - 1); state.editing = null; render(); } }, "←"),
                    el("button", { type: "button", title: "Move right", "aria-label": "Move column right", onclick: () => { move(page.columns, c, c + 1); state.editing = null; render(); } }, "→"),
                    el("button", { type: "button", title: "Remove column", "aria-label": "Remove column", onclick: () => {
                        if (!confirm(`Remove column ${c + 1} and its ${column.widgets.length} widgets?`)) return;
                        page.columns.splice(c, 1); state.editing = null; markDirty(); render();
                    } }, "×"))),
            size,
            list,
            el("div", { class: "builder-add" }, typeSelect,
                el("button", { type: "button", onclick: () => {
                    column.widgets.push({ fields: [{ k: "type", v: { s: typeSelect.value, t: "str" } }] });
                    state.editing = { column: c, widget: column.widgets.length - 1 };
                    markDirty(); render();
                } }, "Add widget"),
                el("select", { "aria-label": "Add a ready-made widget", onchange: (event) => {
                    state.editing = null;
                    if (event.target.value === "apps") {
                        state.recipeForm = null;
                        state.appsForm = { column: c, apps: null, error: "" };
                        render();
                        loadApps();
                        return;
                    }
                    const recipe = state.recipes[Number(event.target.value)];
                    if (!recipe) return;
                    state.appsForm = null;
                    state.recipeForm = { column: c, recipe };
                    render();
                } }, el("option", { value: "" }, "Add a ready-made widget..."),
                    el("option", { value: "apps" }, "Your Home Assistant apps"),
                    ...state.recipes.map((recipe, i) => el("option", { value: i, title: recipe.description }, recipe.title))))));
    });

    columns.append(el("button", { type: "button", class: "builder-add-column", onclick: () => {
        page.columns.push({ fields: [{ k: "size", v: { s: "small", t: "str" } }], widgets: [] });
        markDirty(); render();
    } }, "Add column"));

    renderEditor();
}

// Drag and drop moves a widget within a column or to another one; the arrow buttons do the
// same for keyboards and touch screens, where HTML drag and drop doesn't work.
let dragging = null; // {column, widget} being dragged

function isLowerHalf(element, event) {
    const box = element.getBoundingClientRect();
    return event.clientY > box.top + box.height / 2;
}

function clearDropMarks() {
    for (const marked of document.querySelectorAll(".builder-drop-before, .builder-drop-after, .builder-drop-end, .builder-dragging")) {
        marked.classList.remove("builder-drop-before", "builder-drop-after", "builder-drop-end", "builder-dragging");
    }
}

// dropTarget makes element accept a dragged widget; position(event) gives [column, index] to put it at.
function dropTarget(element, position, mark = () => element.classList.add("builder-drop-end")) {
    element.addEventListener("dragover", (event) => {
        if (!dragging) return;
        event.preventDefault();
        event.stopPropagation();
        event.dataTransfer.dropEffect = "move";
        clearDropMarks();
        mark(event);
    });
    element.addEventListener("dragleave", () => element.classList.remove("builder-drop-before", "builder-drop-after", "builder-drop-end"));
    element.addEventListener("drop", (event) => {
        if (!dragging) return;
        event.preventDefault();
        event.stopPropagation();
        const [column, index] = position(event);
        moveWidget(dragging.column, dragging.widget, column, index);
        dragging = null;
    });
}

function moveWidget(fromColumn, fromIndex, toColumn, toIndex) {
    const columns = currentPage().columns;
    const [widget] = columns[fromColumn].widgets.splice(fromIndex, 1);
    if (fromColumn === toColumn && fromIndex < toIndex) toIndex--;
    columns[toColumn].widgets.splice(toIndex, 0, widget);
    state.editing = null;
    if (fromColumn !== toColumn || fromIndex !== toIndex) markDirty();
    render();
}

function moveWidgetToColumn(c, w, target) {
    const page = currentPage();
    if (target < 0 || target >= page.columns.length) return;
    page.columns[target].widgets.push(page.columns[c].widgets.splice(w, 1)[0]);
    state.editing = null;
    markDirty();
    render();
}

function refreshLabels() {
    const page = currentPage();
    if (!page) return;
    for (const label of document.querySelectorAll(".builder-widget-label")) {
        const widget = page.columns[label.dataset.column]?.widgets[label.dataset.widget];
        if (widget) label.textContent = widgetLabel(widget);
    }
    const option = $("builder-page-select").options[state.page];
    if (option) option.textContent = scalarOf(page.fields, "name") || `Page ${state.page + 1}`;
}

function renderRecipeForm(editor) {
    const { column, recipe } = state.recipeForm;
    const values = {};
    editor.append(el("div", { class: "builder-column-header" },
        el("strong", {}, `Column ${column + 1}: add ${recipe.title}`),
        el("button", { type: "button", onclick: () => { state.recipeForm = null; render(); } }, "Cancel")));
    editor.append(el("p", {}, recipe.description, " By ", recipe.author || "unknown", ", from ",
        el("a", { href: recipe.source, target: "_blank", rel: "noreferrer" }, "glanceapp/community-widgets"),
        ` (${recipe.license}). Fill in the values; the widget is then added to the column for you to check and edit.`));
    for (const variable of recipe.variables) {
        const id = `recipe-${variable.name}`;
        const input = el("input", { id, type: "text", spellcheck: "false",
            value: variable.secret ? "${secret:" + variable.name.toLowerCase() + "}" : "" });
        values[variable.name] = () => input.value;
        const row = el("div", { class: "builder-field" }, el("label", { for: id }, variable.name), input);
        if (variable.secret) {
            const picker = el("select", { "aria-label": `Use a secret for ${variable.name}` },
                el("option", { value: "" }, state.secrets.length ? "Use a secret..." : "No secrets set"),
                ...state.secrets.map((name) => el("option", { value: name }, name)));
            picker.addEventListener("change", () => {
                if (picker.value) input.value = "${secret:" + picker.value + "}";
                picker.value = "";
            });
            row.append(picker);
        }
        editor.append(row);
        if (variable.description) editor.append(el("p", { class: "builder-help" }, variable.description));
    }
    const add = el("button", { type: "button" }, "Add to column");
    add.addEventListener("click", async () => {
        add.disabled = true;
        const filled = Object.fromEntries(Object.entries(values).map(([name, get]) => [name, get()]));
        const data = await request("builder/recipe", { slug: recipe.slug, values: filled });
        add.disabled = false;
        if (data.error) {
            show(data.error, true);
            return;
        }
        const widgets = currentPage().columns[column].widgets;
        widgets.push(data.widget);
        state.recipeForm = null;
        state.editing = { column, widget: widgets.length - 1 };
        markDirty();
        render();
        show(`Added ${recipe.title}. Check it, then Save.`);
    });
    editor.append(add);
}

async function loadApps() {
    const form = state.appsForm;
    const data = await request("builder/apps");
    if (state.appsForm !== form) return;
    form.apps = data.apps || [];
    form.error = data.error || "";
    renderEditor();
}

function renderAppsForm(editor) {
    const form = state.appsForm;
    editor.append(el("div", { class: "builder-column-header" },
        el("strong", {}, `Column ${form.column + 1}: add your Home Assistant apps`),
        el("button", { type: "button", onclick: () => { state.appsForm = null; render(); } }, "Cancel")));
    if (form.error) {
        editor.append(el("p", { class: "settings-result-error" }, form.error));
        return;
    }
    if (!form.apps) {
        editor.append(el("p", {}, "Reading the apps from the Supervisor..."));
        return;
    }
    if (!form.apps.length) {
        editor.append(el("p", {}, "The Supervisor lists no apps."));
        return;
    }
    editor.append(el("p", {}, "Pick the apps to link. Each link opens the app's page in your Home Assistant; the list doesn't follow apps you install or remove later."));
    const boxes = form.apps.map((app) => {
        const id = `app-${app.slug}`;
        const box = el("input", { id, type: "checkbox" });
        box.checked = true;
        const note = [app.state, app.updateAvailable ? "update available" : ""].filter(Boolean).join(", ");
        editor.append(el("div", { class: "builder-field" }, box, el("label", { for: id }, app.name, note ? ` (${note})` : "")));
        return [app.slug, box];
    });
    const add = el("button", { type: "button" }, "Add to column");
    add.addEventListener("click", async () => {
        add.disabled = true;
        const slugs = boxes.filter(([, box]) => box.checked).map(([slug]) => slug);
        const data = await request("builder/apps", { slugs });
        add.disabled = false;
        if (data.error) {
            show(data.error, true);
            return;
        }
        const widgets = currentPage().columns[form.column].widgets;
        widgets.push(data.widget);
        state.appsForm = null;
        state.editing = { column: form.column, widget: widgets.length - 1 };
        markDirty();
        render();
        show(`Added links to ${slugs.length} apps. Check them, then Save.`);
    });
    editor.append(add);
}

function renderEditor() {
    const editor = $("builder-widget-editor");
    editor.replaceChildren();
    const page = currentPage();
    if (state.recipeForm && !state.editing && page && page.columns[state.recipeForm.column]) {
        editor.hidden = false;
        renderRecipeForm(editor);
        return;
    }
    state.recipeForm = null;
    if (state.appsForm && !state.editing && page && page.columns[state.appsForm.column]) {
        editor.hidden = false;
        renderAppsForm(editor);
        return;
    }
    state.appsForm = null;
    const target = state.editing && page && page.columns[state.editing.column]?.widgets[state.editing.widget];
    if (!target) {
        editor.hidden = true;
        return;
    }
    editor.hidden = false;
    const type = scalarOf(target.fields, "type");
    const schema = state.schemas.widgets[type];
    const result = el("pre", { class: "settings-result", role: "status", "aria-live": "polite" });
    editor.append(el("div", { class: "builder-column-header" },
        el("strong", {}, `Column ${state.editing.column + 1}, widget ${state.editing.widget + 1}: ${type}`),
        el("button", { type: "button", title: "Run one update of this widget as it is in the form, without saving", onclick: () => testWidget(target, result) }, "Test"),
        el("button", { type: "button", onclick: () => { state.editing = null; render(); } }, "Close")));
    editor.append(result);
    if (!schema) {
        editor.append(el("p", { class: "settings-result-error" }, `Unknown widget type "${type}". Its options are shown as they are.`));
    }
    renderFields(editor, target.fields, schema || [], ["type"]);
}

// Runs one update of the widget on the server and shows the outcome; nothing is saved.
async function testWidget(widget, result) {
    result.classList.remove("settings-result-error");
    result.textContent = "Testing...";
    try {
        const data = await request("builder/test", { widget });
        const took = data.latencyMs >= 1000 ? `${(data.latencyMs / 1000).toFixed(1)} s` : data.latencyMs < 1 ? "under 1 ms" : `${data.latencyMs} ms`;
        if (data.ok) {
            result.textContent = `Worked, in ${took}.`;
        } else {
            const status = data.status ? ` (HTTP ${data.status})` : "";
            result.textContent = data.latencyMs !== undefined && data.latencyMs > 0
                ? `Failed after ${took}${status}:\n${data.error}`
                : `Failed${status}:\n${data.error}`;
            result.classList.add("settings-result-error");
        }
    } catch (e) {
        result.textContent = `Could not reach the app: ${e.message}`;
        result.classList.add("settings-result-error");
    }
}

async function request(path, body) {
    const options = body === undefined
        ? { cache: "no-store" }
        : { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) };
    const response = await fetch(api(path), options);
    try {
        return await response.json();
    } catch (e) {
        return { error: `The app answered ${response.status}.` };
    }
}

async function load() {
    const data = await request("builder");
    if (data.error) {
        show(data.error, true);
        return;
    }
    state.schemas = data.schemas;
    state.secrets = data.secrets;
    state.readyPages = data.readyPages || [];
    state.recipes = data.recipes || [];
    state.copyablePages = data.copyablePages || [];
    $("builder-copy-add").replaceChildren(el("option", { value: "" }, "Copy a page from your config..."),
        ...state.copyablePages.map((page, i) => el("option", { value: i }, scalarOf(page.fields, "name") || `Page ${i + 1}`)));
    $("builder-copy-add").hidden = state.copyablePages.length === 0;
    state.movablePages = data.movablePages || [];
    $("builder-move-add").replaceChildren(el("option", { value: "" }, "Move a page from your config here..."),
        ...state.movablePages.map((page, i) => el("option", { value: i }, page.name || `Page ${page.index + 1}`)));
    $("builder-move-add").hidden = state.movablePages.length === 0;
    $("builder-ready-add").replaceChildren(el("option", { value: "" }, "Add a ready-made page..."),
        ...state.readyPages.map((ready, i) => el("option", { value: i, title: ready.description }, ready.name)));
    state.version = data.version;
    state.pages = data.pages;
    state.theme = data.theme || [];
    state.branding = data.branding || [];
    state.locale = data.locale || [];
    state.siteData = data;
    state.page = Math.min(state.page, Math.max(0, state.pages.length - 1));
    state.editing = null;
    state.dirty = false;
    $("builder-dirty").textContent = "";

    const problem = $("builder-problem");
    $("builder-body").hidden = Boolean(data.problem);
    problem.textContent = data.problem || (data.comments ? "Saving from the page builder rewrites ui/pages.yml, so comments in it are not kept." : "");
    problem.classList.toggle("settings-result-error", Boolean(data.problem));
    renderSiteForms(data);
    render();
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function followReload(savedAt) {
    const saved = new Date(savedAt);
    for (let i = 0; i < 20; i++) {
        await sleep(1000);
        try {
            const data = await request("status");
            if (data.failedAt && new Date(data.failedAt) >= saved) {
                show(`Saved, but the dashboard didn't load it, so the previous version is still showing:\n${data.failure}`, true);
                return;
            }
            if (data.loadedAt && new Date(data.loadedAt) >= saved) {
                show("Saved and applied.");
                return;
            }
        } catch (e) {
            // The app is between servers; try again.
        }
    }
    show("Saved. The dashboard hasn't reloaded yet; check the app's log if it doesn't.");
}

$("builder-page-select").addEventListener("change", (event) => {
    state.page = Number(event.target.value);
    state.editing = null;
    render();
});

$("builder-page-add").addEventListener("click", () => {
    state.pages.push({
        fields: [{ k: "name", v: { s: `New page ${state.pages.length + 1}`, t: "str" } }],
        columns: [{ fields: [{ k: "size", v: { s: "full", t: "str" } }], widgets: [] }],
    });
    state.page = state.pages.length - 1;
    state.editing = null;
    markDirty();
    render();
});

// A ready-made page is inserted like a new one: nothing is written until Save, which checks it.
$("builder-ready-add").addEventListener("change", (event) => {
    const ready = state.readyPages[Number(event.target.value)];
    event.target.value = "";
    if (!ready) return;
    const page = structuredClone(ready.page);
    const taken = new Set(state.pages.map((p) => scalarOf(p.fields, "name")));
    let name = ready.name;
    for (let n = 2; taken.has(name); n++) name = `${ready.name} ${n}`;
    setValue(page.fields, "name", { s: name, t: "str" });
    state.pages.push(page);
    state.page = state.pages.length - 1;
    state.editing = null;
    markDirty();
    render();
    show(`Added the ${name} page. ${ready.description} Then Check and Save.`);
});

// Copying keeps the page's name, since the point is to move it: Settings never edits the
// hand-written config, so the user deletes the original there.
$("builder-copy-add").addEventListener("change", (event) => {
    const source = state.copyablePages[Number(event.target.value)];
    event.target.value = "";
    if (!source) return;
    state.pages.push(structuredClone(source));
    state.page = state.pages.length - 1;
    state.editing = null;
    markDirty();
    render();
    const name = scalarOf(source.fields, "name") || "the page";
    show(`Copied ${name} from your config. To move it here, delete it from your config and Save here. Until you delete it, both show, and this copy gets a numbered address.`);
});

// Moving deletes the page from nuglance.yml (the server keeps a .bak copy) and adds it to
// ui/pages.yml in one step, so the page shows once and is edited here from then on.
$("builder-move-add").addEventListener("change", async (event) => {
    const source = state.movablePages[Number(event.target.value)];
    event.target.value = "";
    if (!source) return;
    if (state.dirty) {
        show("Save or reload first: moving a page saves ui/pages.yml and reloads the page builder.", true);
        return;
    }
    const name = source.name || "the page";
    const note = state.siteData && state.siteData.comments ? " Comments in ui/pages.yml are not kept." : "";
    if (!confirm(`Move ${name} here? It is deleted from nuglance.yml, which keeps a .bak copy, and what it includes is copied into the page. The included files stay as they are.${note}`)) return;
    const data = await request("builder/move", { index: source.index, name: source.name, baseVersion: state.version });
    if (data.error) {
        show(data.error, true);
        return;
    }
    await load();
    state.page = state.pages.length - 1;
    render();
    show(data.message);
});

$("builder-page-up").addEventListener("click", () => { move(state.pages, state.page, state.page - 1); state.page = Math.max(0, state.page - 1); render(); });
$("builder-page-down").addEventListener("click", () => { move(state.pages, state.page, state.page + 1); state.page = Math.min(state.pages.length - 1, state.page + 1); render(); });
$("builder-page-remove").addEventListener("click", () => {
    const page = currentPage();
    if (!page || !confirm(`Remove the page "${scalarOf(page.fields, "name")}" and all its widgets?`)) return;
    state.pages.splice(state.page, 1);
    state.page = Math.max(0, state.page - 1);
    state.editing = null;
    markDirty();
    render();
});

$("builder-check").addEventListener("click", async () => {
    show("Checking...");
    try {
        const data = await request("builder/check", { pages: state.pages, theme: state.theme, branding: state.branding, locale: state.locale, baseVersion: state.version });
        show(data.ok ? data.message : data.error, !data.ok);
        $("builder-yaml").textContent = data.yaml || "";
    } catch (e) {
        show(`Could not reach the app: ${e.message}`, true);
    }
});

$("builder-save").addEventListener("click", async () => {
    show("Saving...");
    try {
        const data = await request("builder", { pages: state.pages, theme: state.theme, branding: state.branding, locale: state.locale, baseVersion: state.version });
        if (!data.ok) {
            show(data.error, true);
            return;
        }
        state.version = data.version;
        state.dirty = false;
        $("builder-dirty").textContent = "";
        show(data.message);
        window.dispatchEvent(new CustomEvent("settings:saved", { detail: { from: "builder" } }));
        if (data.savedAt) await followReload(data.savedAt);
    } catch (e) {
        show(`Could not reach the app: ${e.message}`, true);
    }
});

$("builder-locale-ha").addEventListener("click", async () => {
    const button = $("builder-locale-ha");
    button.disabled = true;
    show("Reading Home Assistant's settings...");
    try {
        const data = await request("builder/ha-locale", {});
        if (data.error) {
            show(data.error, true);
            return;
        }
        const filled = [];
        if (data.language) {
            setValue(state.locale, "language", text(data.language));
            filled.push(`language ${data.language}`);
        }
        if (data.units) {
            setValue(state.locale, "units", text(data.units));
            filled.push(`units ${data.units}`);
        }
        renderSiteForms(state.siteData);
        show(filled.length
            ? `Filled in ${filled.join(" and ")} from Home Assistant. Save to keep them.`
            : "Home Assistant didn't give a language or unit system the form can use.", !filled.length);
    } finally {
        button.disabled = false;
    }
});

$("builder-discard").addEventListener("click", () => {
    if (state.dirty && !confirm("Discard your unsaved changes?")) return;
    load().catch((e) => show(`Could not load the page builder: ${e.message}`, true));
    show("");
});

// The text editor saves the same file; reload unless there are unsaved changes here.
window.addEventListener("settings:saved", (event) => {
    if (event.detail.from === "builder") return;
    if (state.dirty) {
        show("ui/pages.yml was changed in the text editor. Discard to load it; saving here would be refused.", true);
        return;
    }
    load();
});

window.addEventListener("beforeunload", (event) => {
    if (state.dirty) event.preventDefault();
});

load().catch((e) => show(`Could not load the page builder: ${e.message}`, true));
