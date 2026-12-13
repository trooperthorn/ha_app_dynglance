import { setupPopovers } from './popover.js';
import { setupMasonries, unwrapMasonries } from './masonry.js';
import { setupWidgetCollapse, syncCollapsibleWidgets } from './widget-collapse.js';
import { throttledDebounce, isElementVisible, openURLInNewTab } from './utils.js';
import { elem, find, findAll } from './templating.js';

async function fetchPageContent(pageData) {
    const response = await fetch(`${pageData.baseURL}/api/pages/${pageData.slug}/content/`);
    const content = await response.text();

    return {
        content,
        isCacheBuilding: response.headers.get("X-DynGlance-Cache-Building") === "true",
    };
}

let carouselResizeListenerInitialized = false;

function setupCarousels() {
    const carouselElements = document.getElementsByClassName("carousel-container");

    if (carouselElements.length == 0) {
        return;
    }

    if (!carouselResizeListenerInitialized) {
        carouselResizeListenerInitialized = true;

        const determineAllSideCutoffs = throttledDebounce(() => {
            const carousels = document.getElementsByClassName("carousel-container");

            for (let i = 0; i < carousels.length; i++) {
                if (carousels[i]._determineSideCutoffs) carousels[i]._determineSideCutoffs();
            }
        }, 20, 100);

        window.addEventListener("resize", determineAllSideCutoffs);
    }

    for (let i = 0; i < carouselElements.length; i++) {
        const carousel = carouselElements[i];

        if (carousel.dataset.initialized) continue;
        carousel.dataset.initialized = "true";

        carousel.classList.add("show-right-cutoff");
        const itemsContainer = carousel.getElementsByClassName("carousel-items-container")[0];

        const determineSideCutoffs = () => {
            if (itemsContainer.scrollLeft != 0) {
                carousel.classList.add("show-left-cutoff");
            } else {
                carousel.classList.remove("show-left-cutoff");
            }

            if (Math.ceil(itemsContainer.scrollLeft) + itemsContainer.clientWidth < itemsContainer.scrollWidth) {
                carousel.classList.add("show-right-cutoff");
            } else {
                carousel.classList.remove("show-right-cutoff");
            }
        }

        const determineSideCutoffsRateLimited = throttledDebounce(determineSideCutoffs, 20, 100);

        // A morph reuses the container while wiping data-initialized, so drop the previous handler.
        if (itemsContainer._carouselScrollHandler) {
            itemsContainer.removeEventListener("scroll", itemsContainer._carouselScrollHandler);
        }

        itemsContainer._carouselScrollHandler = determineSideCutoffsRateLimited;
        itemsContainer.addEventListener("scroll", determineSideCutoffsRateLimited);
        carousel._determineSideCutoffs = determineSideCutoffs;

        if (pageSetupComplete) {
            determineSideCutoffs();
        } else {
            afterContentReady(determineSideCutoffs);
        }
    }
}

const minuteInSeconds = 60;
const hourInSeconds = minuteInSeconds * 60;
const dayInSeconds = hourInSeconds * 24;
const monthInSeconds = dayInSeconds * 30.4;
const yearInSeconds = dayInSeconds * 365;

function timestampToRelativeTime(timestamp) {
    let delta = Math.round((Date.now() / 1000) - timestamp);
    let prefix = "";

    if (delta < 0) {
        delta = -delta;
        prefix = "in ";
    }

    if (delta < minuteInSeconds) {
        return prefix + "1m";
    }
    if (delta < hourInSeconds) {
        return prefix + Math.floor(delta / minuteInSeconds) + "m";
    }
    if (delta < dayInSeconds) {
        return prefix + Math.floor(delta / hourInSeconds) + "h";
    }
    if (delta < monthInSeconds) {
        return prefix + Math.floor(delta / dayInSeconds) + "d";
    }
    if (delta < yearInSeconds) {
        return prefix + Math.floor(delta / monthInSeconds) + "mo";
    }

    return prefix + Math.floor(delta / yearInSeconds) + "y";
}

function updateRelativeTimeForElements(elements)
{
    for (let i = 0; i < elements.length; i++)
    {
        const element = elements[i];
        const timestamp = element.dataset.dynamicRelativeTime;

        if (timestamp === undefined)
            continue

        element.textContent = timestampToRelativeTime(timestamp);
    }
}

let keybindState = { pressedKeys: [], chordTimeout: null };

function normalizedEventKey(event) {
    const key = event.key.toLowerCase();
    if (/^[a-z0-9]$/.test(key)) return key;
    // Use physical key codes so existing binds still work on non-English keyboard layouts
    if (/^Key[A-Z]$/.test(event.code)) return event.code.slice(3).toLowerCase();
    if (/^Digit[0-9]$/.test(event.code)) return event.code.slice(5);
    return "";
}

function setupKeybinds() {
    const nav = document.querySelector("nav.nav");
    if (!nav) return;

    const CHORD_TIMEOUT_MS = 1500;

    function getLinks() {
        return Array.from(nav.querySelectorAll("a[data-key-bind]"));
    }

    function normalizedBind(link) {
        return link.dataset.keyBind.trim().toLowerCase();
    }

    function resetKeybindState() {
        keybindState.pressedKeys = [];
        getLinks().forEach(link => {
            const hint = link.querySelector(".nav-keybind-hint");
            if (hint) hint.classList.remove("is-active");
        });
    }

    function activateMatchingHints(prefix) {
        const p = prefix.join(" ");
        getLinks().forEach(link => {
            const bind = normalizedBind(link);
            const hint = link.querySelector(".nav-keybind-hint");
            if (!hint) return;
            const isMatching = bind.startsWith(p);
            hint.classList.toggle("is-active", isMatching);
            if (isMatching && bind.includes(" ")) {
                const parts = bind.split(" ");
                hint.textContent = parts.slice(1).join(" ");
            }
        });
    }

    document.addEventListener("keydown", (event) => {
        const tag = document.activeElement.tagName;
        if (['INPUT', 'TEXTAREA', 'SELECT'].includes(tag)) return;
        if (document.activeElement.isContentEditable) return;
        if (event.ctrlKey || event.metaKey || event.altKey) return;

        const key = normalizedEventKey(event);
        if (!key) return;

        clearTimeout(keybindState.chordTimeout);

        const candidate = [...keybindState.pressedKeys, key];
        const candidateStr = candidate.join(" ");

        const links = getLinks();
        const exactMatch = links.find(l => normalizedBind(l) === candidateStr);
        const partialMatch = links.some(l => normalizedBind(l).startsWith(candidateStr + " "));

        if (exactMatch) {
            event.preventDefault();
            resetKeybindState();
            window.location.href = exactMatch.href;
            return;
        }

        if (partialMatch) {
            event.preventDefault();
            keybindState.pressedKeys = candidate;
            activateMatchingHints(keybindState.pressedKeys);
            keybindState.chordTimeout = setTimeout(resetKeybindState, CHORD_TIMEOUT_MS);
            return;
        }

        resetKeybindState();
    }, true);
}

function setupSearchBoxes() {
    const searchWidgets = document.getElementsByClassName("search");

    if (searchWidgets.length == 0) {
        return;
    }

    for (let i = 0; i < searchWidgets.length; i++) {
        const widget = searchWidgets[i];
        const defaultSearchUrl = widget.dataset.defaultSearchUrl;
        const target = widget.dataset.target || "_blank";
        const newTab = widget.dataset.newTab === "true";
        const formElement = widget.getElementsByClassName("search-form")[0];
        const inputElement = widget.getElementsByClassName("search-input")[0];
        const bangElement = widget.getElementsByClassName("search-bang")[0];
        const bangIconElement = widget.querySelector(".search-bang-icon");
        const searchIconElement = widget.querySelector(".search-icon");
        const bangs = widget.querySelectorAll(".search-bangs > input");
        const bangsMap = {};
        const kbdElement = widget.getElementsByTagName("kbd")[0];
        let currentBang = null;
        let lastQuery = "";

        for (let j = 0; j < bangs.length; j++) {
            const bang = bangs[j];
            bangsMap[bang.dataset.shortcut] = bang;
        }

        const submitSearch = (openInNewTab) => {
            const input = inputElement.value.trim();
            let query;
            let searchUrlTemplate;

            if (currentBang != null) {
                const shortcut = currentBang.dataset.shortcut;
                const rawQuery = input.startsWith(shortcut) ? input.slice(shortcut.length) : input;
                query = rawQuery.trim();
                searchUrlTemplate = currentBang.dataset.url;
            } else {
                query = input;
                searchUrlTemplate = defaultSearchUrl;
            }
            if (query.length == 0 && currentBang == null) {
                return;
            }

            const encodedQuery = encodeURIComponent(query);
            const url = searchUrlTemplate
                .replace("!QUERY!", encodedQuery)
                .replace("{QUERY}", encodedQuery);

            if (openInNewTab) {
                window.open(url, target).focus();
            } else {
                window.location.href = url;
            }

            lastQuery = query;
            inputElement.value = "";
            changeCurrentBang(null);
        };

        const handleKeyDown = (event) => {
            if (event.key == "Escape") {
                inputElement.blur();
                return;
            }

            if (event.key == "Enter") {
                // Prevent the form submit event from firing a second search after
                // keydown already handled submission.
                event.preventDefault();
                const openInNewTab = newTab && !event.ctrlKey || !newTab && event.ctrlKey;
                submitSearch(openInNewTab);
                return;
            }

            if (event.key == "ArrowUp" && lastQuery.length > 0) {
                inputElement.value = lastQuery;
                return;
            }
        };

        formElement.addEventListener("submit", (event) => {
            event.preventDefault();
            submitSearch(newTab);
        });

        const changeCurrentBang = (bang) => {
            currentBang = bang;
            bangElement.textContent = bang != null ? bang.dataset.title : "";
            if (bangIconElement) {
                if (bang != null && bang.dataset.icon) {
                    bangIconElement.src = bang.dataset.icon;
                    bangIconElement.classList.toggle("flat-icon", bang.dataset.iconAutoInvert === "true");
                    bangIconElement.classList.add("active");
                    if (searchIconElement) searchIconElement.style.display = "none";
                } else {
                    bangIconElement.classList.remove("active");
                    bangIconElement.src = "";
                    if (searchIconElement) searchIconElement.style.display = "";
                }
            }
        }

        const handleInput = (event) => {
            const value = event.target.value.trim();
            if (value in bangsMap) {
                changeCurrentBang(bangsMap[value]);
                return;
            }

            const words = value.split(" ");
            if (words.length >= 2 && words[0] in bangsMap) {
                changeCurrentBang(bangsMap[words[0]]);
                return;
            }

            changeCurrentBang(null);
        };

        inputElement.addEventListener("focus", () => {
            document.addEventListener("keydown", handleKeyDown);
            document.addEventListener("input", handleInput);
        });
        inputElement.addEventListener("blur", () => {
            document.removeEventListener("keydown", handleKeyDown);
            document.removeEventListener("input", handleInput);
        });

        document.addEventListener("keydown", (event) => {
            if (['INPUT', 'TEXTAREA'].includes(document.activeElement.tagName)) return;
            if (event.code != "KeyS") return;
            if (event.ctrlKey || event.metaKey || event.altKey) return;
            if (keybindState.pressedKeys.length > 0) return; // Don't trigger search if in chord

            inputElement.focus();
            event.preventDefault();
        });

        kbdElement.addEventListener("mousedown", () => {
            requestAnimationFrame(() => inputElement.focus());
        });

        // Handle autofocus for dynamically loaded content
        if (inputElement.hasAttribute("autofocus")) {
            // Use requestAnimationFrame to ensure DOM is fully ready
            requestAnimationFrame(() => {
                inputElement.focus();
            });
        }

        // Search Autocomplete
        if (widget.dataset.autocomplete === "true") {
            const autocompleteEl = widget.querySelector(".search-autocomplete");
            let acItems = [];
            let acIndex = -1;
            let acDebounce = null;
            let acVisible = false;
            let acAbove = false;
            let acRepositioner = null;
            let acRepositionFrame = null;

            const repositionAC = () => {
                const rect = widget.getBoundingClientRect();
                const viewportH = window.innerHeight;
                const spaceBelow = viewportH - rect.bottom;
                const spaceAbove = rect.top;
                const maxH = 280;

                // Switch to above if not enough space below and more space above
                const goAbove = spaceBelow < 120 && spaceAbove > spaceBelow;

                autocompleteEl.style.left = rect.left + "px";
                autocompleteEl.style.width = rect.width + "px";

                if (goAbove) {
                    autocompleteEl.style.top = "";
                    autocompleteEl.style.bottom = (viewportH - rect.top) + "px";
                    autocompleteEl.style.maxHeight = Math.min(maxH, spaceAbove - 4) + "px";
                } else {
                    autocompleteEl.style.top = rect.bottom + "px";
                    autocompleteEl.style.bottom = "";
                    autocompleteEl.style.maxHeight = Math.min(maxH, spaceBelow - 4) + "px";
                }

                if (goAbove !== acAbove) {
                    acAbove = goAbove;
                }

                // Keep direction classes in sync on every reposition so the initial
                // below state also receives its border adjustments.
                autocompleteEl.classList.toggle("search-autocomplete-above", goAbove);
                widget.classList.toggle("search-suggestions-above", goAbove);
                widget.classList.toggle("search-suggestions-below", !goAbove);
            };

            const throttledRepositionAC = () => {
                if (acRepositionFrame) return;
                acRepositionFrame = requestAnimationFrame(() => {
                    repositionAC();
                    acRepositionFrame = null;
                });
            };

            const showAC = () => {
                repositionAC();
                if (!acRepositioner) {
                    acRepositioner = throttledRepositionAC;
                    window.addEventListener("scroll", throttledRepositionAC, { passive: true });
                    window.addEventListener("resize", throttledRepositionAC, { passive: true });
                }
                autocompleteEl.classList.add("active");
                acVisible = true;
            };

            const hideAC = () => {
                if (acRepositioner) {
                    window.removeEventListener("scroll", acRepositioner);
                    window.removeEventListener("resize", acRepositioner);
                    acRepositioner = null;
                }
                if (acRepositionFrame) {
                    cancelAnimationFrame(acRepositionFrame);
                    acRepositionFrame = null;
                }
                autocompleteEl.classList.remove("active", "search-autocomplete-above");
                widget.classList.remove("search-suggestions-above", "search-suggestions-below");
                acVisible = false;
                acAbove = false;
                acIndex = -1;
            };

            const setACIndex = (i) => {
                const items = autocompleteEl.querySelectorAll(".search-autocomplete-item");
                items.forEach((el, j) => el.classList.toggle("selected", j === i));
                acIndex = i;
            };

            const renderAC = (suggestions) => {
                acItems = suggestions;
                acIndex = -1;
                autocompleteEl.innerHTML = "";
                if (suggestions.length === 0) { hideAC(); return; }
                suggestions.forEach((phrase, idx) => {
                    const item = document.createElement("div");
                    item.className = "search-autocomplete-item";
                    item.textContent = phrase;
                    item.addEventListener("mousedown", (e) => {
                        e.preventDefault();
                        inputElement.value = phrase;
                        hideAC();
                        submitSearch(newTab);
                    });
                    item.addEventListener("mousemove", () => {
                        setACIndex(idx);
                    });
                    autocompleteEl.appendChild(item);
                });
                showAC();
            };

            const fetchSuggestions = (query) => {
                if (!query || query.length < 2 || currentBang != null) {
                    hideAC();
                    return;
                }
                const provider = widget.dataset.autocompleteProvider || "duckduckgo";
                fetch(pageData.baseURL + "/api/search/autocomplete?q=" + encodeURIComponent(query) + "&provider=" + encodeURIComponent(provider))
                    .then((r) => r.json())
                    .then((data) => {
                        if (inputElement.value.trim() !== query) return;
                        renderAC(data.map((d) => d.phrase));
                    })
                    .catch(() => hideAC());
            };

            inputElement.addEventListener("input", () => {
                const value = inputElement.value.trim();
                clearTimeout(acDebounce);
                if (!value || currentBang != null) { hideAC(); return; }
                acDebounce = setTimeout(() => fetchSuggestions(value), 220);
            });

            inputElement.addEventListener("keydown", (event) => {
                if (!acVisible) return;
                if (event.key === "ArrowDown") {
                    event.preventDefault();
                    setACIndex(Math.min(acIndex + 1, acItems.length - 1));
                } else if (event.key === "ArrowUp") {
                    event.preventDefault();
                    setACIndex(Math.max(acIndex - 1, -1));
                } else if (event.key === "Enter" && acIndex >= 0) {
                    event.preventDefault();
                    inputElement.value = acItems[acIndex];
                    hideAC();
                    submitSearch(newTab);
                } else if (event.key === "Escape") {
                    hideAC();
                }
            });

            // Delay hide to guard against spurious blur (e.g. Chrome scroll-on-focus
            // near viewport bottom). Only close if focus genuinely left the input.
            inputElement.addEventListener("blur", () => {
                setTimeout(() => {
                    if (document.activeElement !== inputElement) {
                        hideAC();
                    }
                }, 200);
            });
        }
    }
}

function setupDynamicRelativeTime() {
    // Always do an immediate update pass (new elements may have arrived)
    updateRelativeTimeForElements(document.querySelectorAll("[data-dynamic-relative-time]"));

    if (dynamicRelativeTimeInitialized) return;
    dynamicRelativeTimeInitialized = true;

    const updateInterval = 60 * 1000;
    let lastUpdateTime = Date.now();

    const updateElementsAndTimestamp = () => {
        updateRelativeTimeForElements(document.querySelectorAll("[data-dynamic-relative-time]"));
        lastUpdateTime = Date.now();
    };

    const scheduleRepeatingUpdate = () => setInterval(updateElementsAndTimestamp, updateInterval);

    if (document.hidden === undefined) {
        scheduleRepeatingUpdate();
        return;
    }

    let timeout = scheduleRepeatingUpdate();

    document.addEventListener("visibilitychange", () => {
        if (document.hidden) {
            clearTimeout(timeout);
            return;
        }

        const delta = Date.now() - lastUpdateTime;

        if (delta >= updateInterval) {
            updateElementsAndTimestamp();
            timeout = scheduleRepeatingUpdate();
            return;
        }

        timeout = setTimeout(() => {
            updateElementsAndTimestamp();
            timeout = scheduleRepeatingUpdate();
        }, updateInterval - delta);
    });
}

const _groupTabSetters = new WeakMap();
let _groupHashListenerInitialized = false;

function groupTabSlug(text) {
    return text.trim().toLowerCase().replace(/[^\p{L}\p{N}]+/gu, "-").replace(/^-+|-+$/g, "");
}

function groupTabIndexFromHash(titles) {
    let wanted;
    try {
        wanted = groupTabSlug(decodeURIComponent(window.location.hash.slice(1)));
    } catch (e) {
        return -1;
    }

    if (wanted === "") return -1;

    for (let i = 0; i < titles.length; i++) {
        if (groupTabSlug(titles[i].textContent) === wanted) return i;
    }

    return -1;
}

// Widget IDs change on every config reload, so the page slug and group position make the steadier key.
function groupTabStorageKey(groupIndex) {
    return `dynglance-group-tab:${pageData.slug}:${groupIndex}`;
}

function readStoredGroupTab(groupIndex) {
    try {
        return parseInt(sessionStorage.getItem(groupTabStorageKey(groupIndex)) ?? "", 10);
    } catch (e) {
        return NaN;
    }
}

function storeGroupTab(groupIndex, tab) {
    try {
        sessionStorage.setItem(groupTabStorageKey(groupIndex), String(tab));
    } catch (e) {}
}

function setupGroups() {
    const groups = document.getElementsByClassName("widget-type-group");

    if (groups.length == 0) {
        return;
    }

    if (!_groupHashListenerInitialized) {
        _groupHashListenerInitialized = true;

        window.addEventListener("hashchange", () => {
            for (const group of document.getElementsByClassName("widget-type-group")) {
                const headerEl = group.getElementsByClassName("widget-header")[0];
                const setCurrentTab = headerEl && _groupTabSetters.get(headerEl);
                const tab = setCurrentTab ? groupTabIndexFromHash(headerEl.children) : -1;

                if (tab >= 0) setCurrentTab(tab);
            }
        });
    }

    for (let g = 0; g < groups.length; g++) {
        const group = groups[g];

        const headerEl = group.getElementsByClassName("widget-header")[0];
        if (!headerEl) continue;

        const titles = headerEl.children;
        // A tab kept across a live update wins, then a #tab-title deep link, then the tab chosen earlier this session.
        let current = parseInt(group.dataset.currentTab ?? "", 10);

        if (Number.isNaN(current)) {
            current = groupTabIndexFromHash(titles);
        }

        if (current < 0) {
            current = readStoredGroupTab(g);
        }

        if (Number.isNaN(current) || current < 0 || current >= titles.length) {
            current = 0;
        }

        if (_groupTabSetters.has(headerEl)) {
            _groupTabSetters.get(headerEl)(current);
            continue;
        }

        const tabs = group.getElementsByClassName("widget-group-contents")[0].children;

        const setCurrentTab = (nextCurrent) => {
            current = nextCurrent;
            group.dataset.currentTab = String(nextCurrent);
            storeGroupTab(g, nextCurrent);

            for (let i = 0; i < titles.length; i++) {
                titles[i].classList.remove("widget-group-title-current");
                titles[i].setAttribute("aria-selected", "false");
                tabs[i].classList.remove("widget-group-content-current");
                tabs[i].setAttribute("aria-hidden", "true");
            }

            const title = titles[nextCurrent];
            const tab = tabs[nextCurrent];

            if (!title || !tab) {
                return;
            }

            title.classList.add("widget-group-title-current");
            title.setAttribute("aria-selected", "true");
            tab.classList.add("widget-group-content-current");
            tab.setAttribute("aria-hidden", "false");
        };

        for (let t = 0; t < titles.length; t++) {
            const title = titles[t];

            if (title.dataset.titleUrl !== undefined) {
                title.addEventListener("mousedown", (event) => {
                    if (event.button != 1) {
                        return;
                    }

                    openURLInNewTab(title.dataset.titleUrl, false);
                    event.preventDefault();
                });
            }

            title.addEventListener("click", () => {
                if (t == current) {
                    if (title.dataset.titleUrl !== undefined) {
                        openURLInNewTab(title.dataset.titleUrl);
                    }

                    return;
                }

                for (let i = 0; i < titles.length; i++) {
                    titles[i].classList.remove("widget-group-title-current");
                    titles[i].setAttribute("aria-selected", "false");
                    tabs[i].classList.remove("widget-group-content-current");
                    tabs[i].setAttribute("aria-hidden", "true");
                }

                if (current < t) {
                    tabs[t].dataset.direction = "right";
                } else {
                    tabs[t].dataset.direction = "left";
                }

                // Live updates switch the entrance animation off; only a click should replay it.
                tabs[t].style.animation = '';
                setCurrentTab(t);

                // A #tab link would otherwise win over this choice on the next reload.
                if (groupTabIndexFromHash(titles) >= 0) {
                    history.replaceState(null, "", "#" + groupTabSlug(title.textContent));
                }
            });
        }

        _groupTabSetters.set(headerEl, setCurrentTab);
        setCurrentTab(current);
    }
}

function setupImageFallbacks() {
    document.querySelectorAll("img[data-fallback-src]:not([loading=lazy])").forEach(img => {
        if (img._fallbackHandler) {
            img.removeEventListener("error", img._fallbackHandler);
        }

        const handler = function() {
            img.removeEventListener("error", handler);
            const fallback = img.dataset.fallbackSrc;
            if (fallback && img.src !== fallback) {
                img.src = fallback;
            }
        };

        img._fallbackHandler = handler;
        img.addEventListener("error", handler);
    });
}

function setupLazyImages() {
    const images = document.querySelectorAll("img[loading=lazy]");

    if (images.length == 0) {
        return;
    }

    function imageFinishedTransition(image) {
        image.classList.add("finished-transition");
    }

    const processImages = () => {
        setTimeout(() => {
            for (let i = 0; i < images.length; i++) {
                const image = images[i];

                if (image.dataset.lazyInitialized) continue;
                image.dataset.lazyInitialized = "true";

                const handleLoad = () => {
                    image.classList.add("loaded");
                    setTimeout(() => imageFinishedTransition(image), 400);
                };

                const handleError = () => {
                    const fallbackSrc = image.dataset.fallbackSrc;
                    if (fallbackSrc && image.src !== fallbackSrc) {
                        image.src = fallbackSrc;
                        return;
                    }

                    image.style.display = "none";
                };

                if (image.complete) {
                    // Check if the image loaded successfully
                    if (image.naturalHeight > 0) {
                        image.classList.add("cached");
                        setTimeout(() => imageFinishedTransition(image), 1);
                    } else {
                        // Image failed to load, try fallback
                        handleError();
                    }
                } else {
                    image.addEventListener("load", handleLoad);
                    image.addEventListener("error", handleError);
                }
            }
        }, 1);
    };

    if (pageSetupComplete) {
        processImages();
    } else {
        afterContentReady(processImages);
    }
}

function getCollapsibleContainerStates(element) {
    const allContainers = [...element.querySelectorAll('.collapsible-container')];
    return allContainers.map((container) => container.classList.contains('container-expanded'));
}

function restoreCollapsibleContainerStates(element, containerStates) {
    if (!containerStates.length) return;

    const allContainers = [...element.querySelectorAll('.collapsible-container')];

    for (let index = 0; index < containerStates.length; index++) {
        const container = allContainers[index];
        if (!container) continue;

        const button = container.nextElementSibling;
        if (button && button.classList.contains('expand-toggle-button')) {
            const shouldBeExpanded = containerStates[index];
            const isExpanded = container.classList.contains('container-expanded');

            if (isExpanded === shouldBeExpanded) {
                continue;
            }

            container.classList.add('no-reveal-animation');
            if (typeof button.setExpandedState === 'function') {
                button.setExpandedState(shouldBeExpanded, { skipScrollAdjustment: true });
            } else {
                button.click();
            }
        }
    }
}

// A live update can morph the group widget itself, which drops its data-current-tab.
function groupsIncluding(element) {
    const groups = [...element.querySelectorAll('.widget-type-group')];
    return element.classList.contains('widget-type-group') ? [element, ...groups] : groups;
}

function getGroupTabStates(element) {
    const groups = groupsIncluding(element);
    return groups.map((group) => {
        const currentTab = parseInt(group.dataset.currentTab ?? "0", 10);
        return Number.isNaN(currentTab) ? 0 : currentTab;
    });
}

function restoreGroupTabStates(element, groupTabStates) {
    if (!groupTabStates.length) return;

    const groups = groupsIncluding(element);

    for (let index = 0; index < groupTabStates.length; index++) {
        const group = groups[index];
        if (!group) continue;

        group.dataset.currentTab = String(groupTabStates[index]);
    }
}

function attachExpandToggleButton(collapsibleContainer) {
    const showMoreText = "Show more";
    const showLessText = "Show less";

    let expanded = collapsibleContainer.classList.contains("container-expanded");
    const button = document.createElement("button");
    const icon = document.createElement("span");
    icon.classList.add("expand-toggle-button-icon");
    const textNode = document.createTextNode(showMoreText);
    button.classList.add("expand-toggle-button");
    const setExpandedState = (nextExpanded, options = {}) => {
        const skipScrollAdjustment = options.skipScrollAdjustment === true;
        expanded = nextExpanded;

        if (expanded) {
            collapsibleContainer.classList.add("container-expanded");
            button.classList.add("container-expanded");
            textNode.nodeValue = showLessText;
            return;
        }

        const topBefore = skipScrollAdjustment ? 0 : button.getClientRects()[0].top;

        collapsibleContainer.classList.remove("no-reveal-animation");
        collapsibleContainer.classList.remove("container-expanded");
        button.classList.remove("container-expanded");
        textNode.nodeValue = showMoreText;

        if (skipScrollAdjustment) {
            return;
        }

        const topAfter = button.getClientRects()[0].top;

        if (topAfter > 0)
            return;

        window.scrollBy({
            top: topAfter - topBefore,
            behavior: "instant"
        });
    };
    button.append(textNode, icon);
    button.setExpandedState = setExpandedState;
    setExpandedState(expanded, { skipScrollAdjustment: true });
    button.addEventListener("click", () => setExpandedState(!expanded));

    collapsibleContainer.after(button);

    return button;
};


function setupCollapsibleLists() {
    const collapsibleLists = document.querySelectorAll(".list.collapsible-container");

    if (collapsibleLists.length == 0) {
        return;
    }

    for (let i = 0; i < collapsibleLists.length; i++) {
        const list = collapsibleLists[i];

        if (list.dataset.collapseAfter === undefined) {
            continue;
        }

        const collapseAfter = parseInt(list.dataset.collapseAfter);

        const existingButton = list.nextElementSibling && list.nextElementSibling.classList.contains("expand-toggle-button")
            ? list.nextElementSibling
            : null;

        if (collapseAfter == -1) {
            if (existingButton) {
                existingButton.remove();
            }
            continue;
        }

        if (list.children.length <= collapseAfter) {
            if (existingButton) {
                existingButton.remove();
            }

            list.classList.remove("container-expanded");
            list.classList.remove("no-reveal-animation");

            for (let c = 0; c < list.children.length; c++) {
                const child = list.children[c];
                child.classList.remove("collapsible-item");
                child.style.removeProperty("animation-delay");
            }

            continue;
        }

        let button = existingButton;

        if (!button || typeof button.setExpandedState !== "function") {
            if (button) {
                button.remove();
            }

            button = attachExpandToggleButton(list);
        }

        if (!button.isConnected) {
            list.after(button);
        }

        for (let c = collapseAfter; c < list.children.length; c++) {
            const child = list.children[c];
            child.classList.add("collapsible-item");
            child.style.animationDelay = ((c - collapseAfter) * 20).toString() + "ms";
        }

        for (let c = 0; c < collapseAfter; c++) {
            const child = list.children[c];
            child.classList.remove("collapsible-item");
            child.style.removeProperty("animation-delay");
        }
    }
}

function setupCollapsibleGrids() {
    const collapsibleGridElements = document.querySelectorAll(".cards-grid.collapsible-container");

    if (collapsibleGridElements.length == 0) {
        return;
    }

    for (let i = 0; i < collapsibleGridElements.length; i++) {
        const gridElement = collapsibleGridElements[i];

        if (gridElement.dataset.collapseAfterRows === undefined) {
            continue;
        }

        const collapseAfterRows = parseInt(gridElement.dataset.collapseAfterRows);

        const existingButton = gridElement.nextElementSibling && gridElement.nextElementSibling.classList.contains("expand-toggle-button")
            ? gridElement.nextElementSibling
            : null;

        if (collapseAfterRows == -1) {
            if (existingButton) {
                existingButton.remove();
            }
            continue;
        }

        let button = existingButton;

        if (!button || typeof button.setExpandedState !== "function") {
            if (button) {
                button.remove();
            }

            button = attachExpandToggleButton(gridElement);
        }

        const getCardsPerRow = () => {
            return parseInt(getComputedStyle(gridElement).getPropertyValue('--cards-per-row'));
        };

        let cardsPerRow;

        const applyCollapsibleItems = (cpr) => {
            const hideItemsAfterIndex = cpr * collapseAfterRows;

            if (hideItemsAfterIndex >= gridElement.children.length) {
                button.style.display = "none";
            } else {
                button.style.removeProperty("display");
            }

            let row = 0;

            for (let i = 0; i < gridElement.children.length; i++) {
                const child = gridElement.children[i];

                if (i >= hideItemsAfterIndex) {
                    child.classList.add("collapsible-item");
                    child.style.animationDelay = (row * 40).toString() + "ms";

                    if (i % cpr + 1 == cpr) {
                        row++;
                    }
                } else {
                    child.classList.remove("collapsible-item");
                    child.style.removeProperty("animation-delay");
                }
            }
        };

        const resolveCollapsibleItems = () => requestAnimationFrame(() => applyCollapsibleItems(cardsPerRow));

        const syncCardsPerRow = getCardsPerRow();
        if (!isNaN(syncCardsPerRow) && syncCardsPerRow > 0) {
            cardsPerRow = syncCardsPerRow;
            applyCollapsibleItems(cardsPerRow);
        }

        // This runs page wide on every widget update
        if (gridElement._collapsibleResizeObserver) {
            gridElement._collapsibleResizeObserver.disconnect();
        }

        const observer = new ResizeObserver(() => {
            if (!isElementVisible(gridElement)) {
                return;
            }

            const newCardsPerRow = getCardsPerRow();

            if (cardsPerRow == newCardsPerRow) {
                return;
            }

            cardsPerRow = newCardsPerRow;
            resolveCollapsibleItems();
        });

        gridElement._collapsibleResizeObserver = observer;

        if (pageSetupComplete) {
            observer.observe(gridElement);
        } else {
            afterContentReady(() => observer.observe(gridElement));
        }
    }
}

const contentReadyCallbacks = [];
let pageSetupComplete = false;
let dynamicRelativeTimeInitialized = false;

function afterContentReady(callback) {
    contentReadyCallbacks.push(callback);
}

// The page's lang is the config's locale language. Plain "en" keeps the "13 December" order.
const pageLanguage = document.documentElement.lang || 'en';
const weekdayFormat = new Intl.DateTimeFormat(pageLanguage, { weekday: 'long' });
const monthFormat = new Intl.DateTimeFormat('en', { month: 'long' });
const dayAndMonthFormat = pageLanguage === 'en'
    ? { format: (date) => date.getDate() + ' ' + monthFormat.format(date) }
    : new Intl.DateTimeFormat(pageLanguage, { day: 'numeric', month: 'long' });

function makeSettableTimeElement(element, hourFormat) {
    const fragment = document.createDocumentFragment();
    const hour = document.createElement('span');
    const minute = document.createElement('span');
    const amPm = document.createElement('span');
    fragment.append(hour, document.createTextNode(':'), minute);

    if (hourFormat == '12h') {
        fragment.append(document.createTextNode(' '), amPm);
    }

    element.append(fragment);

    return (date) => {
        const hours = date.getHours();

        if (hourFormat == '12h') {
            amPm.textContent = hours < 12 ? 'AM' : 'PM';
            hour.textContent = hours % 12 || 12;
        } else {
            hour.textContent = hours < 10 ? '0' + hours : hours;
        }

        const minutes = date.getMinutes();
        minute.textContent = minutes < 10 ? '0' + minutes : minutes;
    };
};

function timeInZone(now, zone) {
    let timeInZone;

    try {
        timeInZone = new Date(now.toLocaleString('en-US', { timeZone: zone }));
    } catch (e) {
        console.error(e);
        timeInZone = now
    }

    const diffInMinutes = Math.round((timeInZone.getTime() - now.getTime()) / 1000 / 60);

    return { time: timeInZone, diffInMinutes: diffInMinutes };
}

function zoneDiffText(diffInMinutes) {
    if (diffInMinutes == 0) {
        return "";
    }

    const sign = diffInMinutes < 0 ? "-" : "+";
    const signText = diffInMinutes < 0 ? "behind" : "ahead";

    diffInMinutes = Math.abs(diffInMinutes);

    const hours = Math.floor(diffInMinutes / 60);
    const minutes = diffInMinutes % 60;
    const hourSuffix = hours == 1 ? "" : "s";

    if (minutes == 0) {
        return { text: `${sign}${hours}h`, title: `${hours} hour${hourSuffix} ${signText}` };
    }

    if (hours == 0) {
        return { text: `${sign}${minutes}m`, title: `${minutes} minutes ${signText}` };
    }

    return { text: `${sign}${hours}h~`, title: `${hours} hour${hourSuffix} and ${minutes} minutes ${signText}` };
}

const clockUpdaters = new Map();
let clockTimerStarted = false;

function tickClocks() {
    const now = new Date();

    for (const [clock, updateClock] of clockUpdaters) {
        if (!clock.isConnected) {
            clockUpdaters.delete(clock);
            continue;
        }

        updateClock(now);
    }

    setTimeout(tickClocks, (60 - now.getSeconds()) * 1000);
}

function setupClocks() {
    const clocks = document.getElementsByClassName('clock');

    if (clocks.length == 0) {
        return;
    }

    for (var i = 0; i < clocks.length; i++) {
        const clock = clocks[i];

        // A morph wipes this marker along with the rendered time, so a morphed clock is set up again.
        if (clock.dataset.clockReady !== undefined) {
            continue;
        }

        const updateCallbacks = [];
        const hourFormat = clock.dataset.hourFormat;
        const localTimeContainer = clock.querySelector('[data-local-time]');
        const localDateElement = localTimeContainer.querySelector('[data-date]');
        const localWeekdayElement = localTimeContainer.querySelector('[data-weekday]');
        const localYearElement = localTimeContainer.querySelector('[data-year]');
        const timeZoneContainers = clock.querySelectorAll('[data-time-in-zone]');

        const setLocalTime = makeSettableTimeElement(
            localTimeContainer.querySelector('[data-time]'),
            hourFormat
        );

        updateCallbacks.push((now) => {
            setLocalTime(now);
            localDateElement.textContent = dayAndMonthFormat.format(now);
            localWeekdayElement.textContent = weekdayFormat.format(now);
            localYearElement.textContent = now.getFullYear();
        });

        for (var z = 0; z < timeZoneContainers.length; z++) {
            const timeZoneContainer = timeZoneContainers[z];
            const diffElement = timeZoneContainer.querySelector('[data-time-diff]');

            const setZoneTime = makeSettableTimeElement(
                timeZoneContainer.querySelector('[data-time]'),
                hourFormat
            );

            updateCallbacks.push((now) => {
                const { time, diffInMinutes } = timeInZone(now, timeZoneContainer.dataset.timeInZone);
                setZoneTime(time);
                const { text, title } = zoneDiffText(diffInMinutes);
                diffElement.textContent = text;
                diffElement.title = title;
            });
        }

        const updateClock = (now) => {
            for (var c = 0; c < updateCallbacks.length; c++)
                updateCallbacks[c](now);
        };

        clockUpdaters.set(clock, updateClock);
        updateClock(new Date());
        clock.dataset.clockReady = '';
    }

    if (!clockTimerStarted) {
        clockTimerStarted = true;
        setTimeout(tickClocks, (60 - new Date().getSeconds()) * 1000);
    }
}

async function setupCalendars() {
    // Snapshot the collection: a built calendar keeps the "calendar" class, so a
    // live collection (and any re-entry of setup) could re-process it.
    const elems = Array.from(document.getElementsByClassName("calendar"));
    if (elems.length == 0) return;

    const calendar = await import ('./calendar.js');

    for (let i = 0; i < elems.length; i++)
        calendar.default(elems[i]);
}

async function setupTodos() {
    const elems = Array.from(document.getElementsByClassName("todo"));
    if (elems.length == 0) return;

    const todo = await import ('./todo.js');

    for (let i = 0; i < elems.length; i++){
        todo.default(elems[i]);
    }
}

// A widget that arrived after page load misses the one-time setups; these are safe to run again.
async function setupLoadedPlaceholder(widget) {
    const todos = widget.getElementsByClassName("todo");
    if (todos.length) {
        const todo = await import('./todo.js');
        for (const elem of todos) todo.default(elem);
    }
    const stopwatches = widget.getElementsByClassName("stopwatch");
    if (stopwatches.length) {
        const stopwatch = await import('./stopwatch.js');
        for (const elem of stopwatches) stopwatch.default(elem);
    }
    setupCameras();
    setupActions();
}

async function setupStopwatches() {
    const elems = document.getElementsByClassName("stopwatch");
    if (elems.length == 0) return;

    const stopwatch = await import('./stopwatch.js');

    for (let i = 0; i < elems.length; i++)
        stopwatch.default(elems[i]);
}

// Ctrl+K or Cmd+K, "/" outside text fields, or a quick launch button opens the launcher.
// "/" is left alone when a page uses it as its key-bind.
let quickLaunchStarted = false;
function setupQuickLaunch() {
    if (quickLaunchStarted) return;
    quickLaunchStarted = true;

    const open = async () => (await import("./quick-launch.js")).default();

    document.addEventListener("keydown", (event) => {
        const typing = ["INPUT", "TEXTAREA", "SELECT"].includes(document.activeElement.tagName) || document.activeElement.isContentEditable;
        const ctrlK = (event.ctrlKey || event.metaKey) && !event.altKey && event.key.toLowerCase() === "k";
        const slash = event.key === "/" && !typing && !event.ctrlKey && !event.metaKey && !event.altKey
            && !document.querySelector('a[data-key-bind="/"]');
        if (!ctrlK && !slash) return;
        event.preventDefault();
        event.stopPropagation();
        open();
    }, true);

    document.addEventListener("click", (event) => {
        if (event.target.closest(".quick-launch-open")) open();
    });
}

// One click handler for every actions widget, so widgets replaced by live updates keep working.
// Buttons with data-action-confirm need a second press within 4 seconds, which also works on touch panels.
let actionsHandlerStarted = false;
function setupActions() {
    if (actionsHandlerStarted || !document.querySelector(".actions-button")) return;
    actionsHandlerStarted = true;

    const setStatus = (button, text, state) => {
        button.classList.remove("actions-ok", "actions-failed", "actions-confirming");
        if (state) button.classList.add(state);
        button.querySelector(".actions-status").textContent = text;
        clearTimeout(button._actionsTimer);
        if (text) button._actionsTimer = setTimeout(() => setStatus(button, "", null), state === "actions-failed" ? 8000 : 4000);
    };

    document.addEventListener("click", async (event) => {
        const button = event.target.closest(".actions-button");
        if (!button || button.getAttribute("aria-busy") === "true") return;
        const widget = button.closest(".widget[data-widget-id]");
        if (!widget) return;

        if (button.closest("[data-controls-locked]")) {
            setStatus(button, "Sign in to use this", "actions-failed");
            return;
        }

        if (button.dataset.actionConfirm && !button.classList.contains("actions-confirming")) {
            setStatus(button, "Press again", "actions-confirming");
            return;
        }

        button.setAttribute("aria-busy", "true");
        setStatus(button, "", null);
        try {
            const response = await fetch(`${pageData.baseURL}/api/widgets/${widget.dataset.widgetId}/action/run/${button.dataset.actionIndex}`, { method: "POST" });
            let result = {};
            try { result = await response.json(); } catch (e) { result = { error: `Failed (${response.status})` }; }
            if (result.ok) {
                setStatus(button, "Done", "actions-ok");
            } else {
                setStatus(button, result.error || `Failed (${response.status})`, "actions-failed");
            }
        } catch (e) {
            setStatus(button, "The app could not be reached", "actions-failed");
        } finally {
            button.removeAttribute("aria-busy");
        }
    });
}

// One ticker for every camera snapshot, so widgets replaced by live updates are picked up.
// A new snapshot is loaded off-screen and swapped in, so the image never flashes empty.
let cameraTickerStarted = false;
function setupCameras() {
    if (cameraTickerStarted || !document.querySelector("img[data-camera-refresh]")) return;
    cameraTickerStarted = true;

    const refresh = (img) => {
        if (img.dataset.cameraLoading) return;
        img.dataset.cameraLoading = "1";
        const url = new URL(img.getAttribute("src"), location.href);
        url.searchParams.set("t", Date.now());
        const next = new Image();
        next.onload = () => {
            img.src = next.src;
            img.classList.remove("camera-unavailable");
            delete img.dataset.cameraLoading;
        };
        next.onerror = () => {
            img.classList.add("camera-unavailable");
            delete img.dataset.cameraLoading;
        };
        next.src = url.toString();
    };

    setInterval(() => {
        if (document.hidden) return;
        const now = Date.now();
        for (const img of document.querySelectorAll("img[data-camera-refresh]")) {
            const due = Number(img.dataset.cameraNext || 0);
            if (now < due) continue;
            if (due !== 0) refresh(img);
            img.dataset.cameraNext = now + Number(img.dataset.cameraRefresh);
        }
    }, 1000);

    document.addEventListener("error", (event) => {
        if (event.target.matches?.("img[data-camera-refresh]")) event.target.classList.add("camera-unavailable");
    }, true);
}

function setupTruncatedElementTitles() {
    const elements = document.querySelectorAll(".text-truncate, .single-line-titles .title, .text-truncate-2-lines, .text-truncate-3-lines");

    if (elements.length == 0) {
        return;
    }

    for (let i = 0; i < elements.length; i++) {
        const element = elements[i];
        if (element.getAttribute("title") === null)
            element.title = element.innerText.trim().replace(/\s+/g, " ");
    }
}

const THEME_STORAGE_KEY = "dynglance-theme";

// Mirror the active theme to localStorage so reloads survive a lost cookie and
// other tabs can pick the change up via the storage event.
function persistTheme(key, css, scheme, color) {
    try {
        localStorage.setItem(THEME_STORAGE_KEY, JSON.stringify({ key: key, css: css, scheme: scheme, color: color }));
    } catch (e) {}
}

// A preset may be named "auto" when auto mode is off, so check that it is on.
function isAutoTheme(key) {
    return key == "auto" && typeof pageData.applyAutoTheme == "function";
}

async function changeTheme(key, onChanged) {
    const response = await fetch(`${pageData.baseURL}/api/set-theme/${key}`, {
        method: "POST",
    });

    if (!response.ok) {
        alert("Failed to set theme: " + response.statusText);
        return;
    }
    const auto = isAutoTheme(key);
    const newThemeStyle = auto ? undefined : await response.text();
    const scheme = response.headers.get("X-Scheme");
    const color = response.headers.get("X-Color");

    const tempStyle = elem("style")
        .html("* { transition: none !important; }")
        .appendTo(document.head);

    if (auto) pageData.applyAutoTheme();
    else pageData.applyTheme(key, newThemeStyle, scheme, color);
    persistTheme(key, newThemeStyle, scheme, color);
    typeof onChanged == "function" && onChanged();
    setTimeout(() => { tempStyle.remove(); }, 10);
}

function initThemePicker() {
    const themeChoicesInMobileNav = find(".mobile-navigation .theme-choices");
    if (!themeChoicesInMobileNav) return;

    const themeChoicesInHeader = find(".header-container .theme-choices");

    if (themeChoicesInHeader) {
        themeChoicesInHeader.replaceWith(
            themeChoicesInMobileNav.cloneNode(true)
        );
    }

    const presetElems = findAll(".theme-choices .theme-preset");
    let themePreviewElems = document.getElementsByClassName("current-theme-preview");
    let isLoading = false;

    function markCurrentPreset(themeKey) {
        let matched = null;
        presetElems.forEach((e) => {
            const isActive = e.dataset.key == themeKey;
            e.classList.toggle("current", isActive);
            e.setAttribute("aria-pressed", isActive ? "true" : "false");
            if (isActive) matched = e;
        });
        if (!matched) return;

        Array.from(themePreviewElems).forEach((preview) => {
            const slot = preview.querySelector(".theme-preset");
            if (!slot) return;

            const clone = matched.cloneNode(true);
            clone.classList.remove("current");
            clone.removeAttribute("aria-pressed");
            clone.setAttribute("aria-label", "Change theme");
            slot.replaceWith(clone);
        });
    }

    markCurrentPreset(pageData.theme);

    presetElems.forEach((presetElement) => {
        const themeKey = presetElement.dataset.key;

        if (themeKey === undefined) {
            return;
        }

        presetElement.addEventListener("click", () => {
            if (themeKey == pageData.theme) return;
            if (isLoading) return;

            isLoading = true;
            changeTheme(themeKey, function() {
                isLoading = false;
                pageData.theme = themeKey;
                markCurrentPreset(themeKey);
            });
        });
    });

    // Live sync when the theme is changed in another tab.
    window.addEventListener("storage", (e) => {
        if (e.key !== THEME_STORAGE_KEY || !e.newValue) return;

        let stored;
        try { stored = JSON.parse(e.newValue); } catch (err) { return; }
        if (!stored || !stored.key || stored.key == pageData.theme) return;

        if (isAutoTheme(stored.key)) pageData.applyAutoTheme();
        else pageData.applyTheme(stored.key, stored.css, stored.scheme, stored.color);
        pageData.theme = stored.key;
        markCurrentPreset(stored.key);
    });
}

function initDesktopNavigationAutoshow() {
    const navContainer = document.querySelector(".header-container-navigation-hover");
    if (!navContainer) {
        return;
    }

    const navAutoshowKey = "dynglance-nav-autoshow";
    const navLinks = navContainer.querySelectorAll(".nav-item");

    let shouldAutoshow = false;
    try {
        shouldAutoshow = sessionStorage.getItem(navAutoshowKey) === "1";
        if (shouldAutoshow) {
            sessionStorage.removeItem(navAutoshowKey);
        }
    } catch (e) {
        shouldAutoshow = false;
    }

    if (shouldAutoshow) {
        navContainer.classList.add("nav-autoshow");

        const hide = () => {
            navContainer.classList.remove("nav-autoshow");
            window.removeEventListener("mousemove", hide, { capture: true });
            window.removeEventListener("scroll", hide, { capture: true });
            navContainer.removeEventListener("mouseleave", hide, { capture: true });
        }

        window.addEventListener("mousemove", hide, { passive: true, once: true, capture: true });
        window.addEventListener("scroll", hide, { passive: true, once: true, capture: true });
        navContainer.addEventListener("mouseleave", hide, { once: true, capture: true });
        setTimeout(() => {
            hide();
        }, 1800);
    }

    for (let i = 0; i < navLinks.length; i++) {
        const navLink = navLinks[i];
        navLink.addEventListener("click", () => {
            try {
                sessionStorage.setItem(navAutoshowKey, "1");
            } catch (e) {
                return;
            }
        });
    }
}

// Something under the finger that scrolls sideways, or takes text, keeps the swipe for itself.
function swipeBelongsToElement(target) {
    if (target.closest('input, textarea, select, [contenteditable], .mobile-navigation, .popover-container')) return true;
    for (let el = target; el && el !== document.body; el = el.parentElement) {
        const overflowX = getComputedStyle(el).overflowX;
        if ((overflowX === 'auto' || overflowX === 'scroll') && el.scrollWidth > el.clientWidth) return true;
    }
    return false;
}

// In the one-column layout, a sideways swipe shows the next or previous column. It stops at the ends.
function setupColumnSwipe() {
    const columns = document.querySelectorAll('.mobile-navigation-input');
    if (columns.length < 2) return;

    let start = null;
    document.addEventListener('touchstart', event => {
        const touch = event.touches[0];
        start = event.touches.length === 1
            && document.documentElement.classList.contains('mobile-layout')
            && !swipeBelongsToElement(event.target)
            ? { x: touch.clientX, y: touch.clientY, time: Date.now() } : null;
    }, { passive: true });

    document.addEventListener('touchend', event => {
        if (!start) return;
        const touch = event.changedTouches[0];
        const dx = touch.clientX - start.x, dy = touch.clientY - start.y;
        const quick = Date.now() - start.time < 800;
        start = null;
        if (!quick || Math.abs(dx) < 60 || Math.abs(dx) < 2 * Math.abs(dy)) return;

        const current = Array.from(columns).findIndex(input => input.checked);
        const next = columns[current + (dx < 0 ? 1 : -1)];
        if (next) next.click();
    }, { passive: true });
}

async function setupPage() {
    initDesktopNavigationAutoshow();

    initThemePicker();

    // If the early restore swapped in a theme the server did not have a cookie
    // for, re-POST it so the server cookie is rewritten and stays in sync.
    if (pageData.serverTheme !== undefined && pageData.serverTheme !== pageData.theme) {
        fetch(`${pageData.baseURL}/api/set-theme/${pageData.theme}`, { method: "POST" }).catch(() => {});
    }

    const pageElement = document.getElementById("page");
    const pageContentElement = document.getElementById("page-content");
    const loadingContainer = document.getElementById("page-loading-container");
    const loadingMessage = document.getElementById("page-loading-message");

    let pageContent = "";
    while (true) {
        const response = await fetchPageContent(pageData);

        if (!response.isCacheBuilding) {
            if (loadingContainer) {
                loadingContainer.classList.remove("cache-building");
            }
            pageContent = response.content;
            break;
        }

        if (loadingContainer) {
            loadingContainer.classList.add("cache-building");
        }
        if (loadingMessage) {
            loadingMessage.textContent = "Building cache...";
        }

        await new Promise(resolve => setTimeout(resolve, 1000));
    }

    pageContentElement.innerHTML = pageContent;

    try {
        setupWidgetCollapse();
        setupPopovers();
        setupClocks()
        await setupCalendars();
        await setupTodos();
        await setupStopwatches();
        setupCameras();
        setupActions();
        setupQuickLaunch();
        setupCarousels();
        setupKeybinds();
        setupColumnSwipe();
        setupSearchBoxes();
        setupCollapsibleLists();
        setupCollapsibleGrids();
        setupGroups();
        setupMasonries();
        setupDynamicRelativeTime();
        setupImageFallbacks();
        setupLazyImages();
        setupPlayingProgressUpdater();
    } finally {
        pageElement.classList.add("content-ready");
        pageElement.setAttribute("aria-busy", "false");

        const footerElement = document.querySelector("footer.footer");
        if (footerElement) {
            footerElement.classList.add("content-ready");
        }

        for (let i = 0; i < contentReadyCallbacks.length; i++) {
            contentReadyCallbacks[i]();
        }

        pageSetupComplete = true;
        _initSSE();

        setTimeout(() => {
            setupTruncatedElementTitles();
        }, 50);

        setTimeout(() => {
            document.body.classList.add("page-columns-transitioned");
        }, 300);
    }
}

async function fetchWidgetContent(widgetElement) {
    const widgetId = widgetElement.dataset.widgetId;
    if (!widgetId) {
        return null;
    }

    try {
        const response = await fetch(`${pageData.baseURL}/api/widgets/${widgetId}/content/`);
        if (!response.ok) {
            throw new Error(`Widget content request failed (${response.status})`);
        }

        const widgetHtml = await response.text();
        const tempDiv = document.createElement("div");
        tempDiv.innerHTML = widgetHtml;

        return tempDiv.querySelector(`.widget[data-widget-id="${widgetId}"]`);
    } catch (error) {
        console.error('Failed to fetch widget content:', error);
        return null;
    }
}

async function updateWidget(widgetElement) {
    setupUserScrollIntentTracking();

    const refreshStartedAt = nowMs();
    const widgetTopBefore = widgetElement.getBoundingClientRect().top;
    const collapsibleContainerStates = getCollapsibleContainerStates(widgetElement);
    const groupTabStates = getGroupTabStates(widgetElement);
    const newWidget = await fetchWidgetContent(widgetElement);

    if (newWidget) {
        if (newWidget.dataset.widgetHidden === "true") {
            widgetElement.dataset.widgetHidden = "true";
        } else {
            widgetElement.removeAttribute("data-widget-hidden");
        }

        syncWidgetUpdateInterval(widgetElement, newWidget);
        syncCollapsibleWidgets(newWidget);
}

    if (newWidget && widgetElement.outerHTML !== newWidget.outerHTML) {
        const oldContent = widgetElement.querySelector('.widget-content');
        const newContent = newWidget.querySelector('.widget-content');

        if (oldContent && newContent) {
            const savedInputs = {};
            for (const input of oldContent.querySelectorAll('input[id]')) {
                if (input.value) savedInputs[input.id] = input.value;
            }

            oldContent.querySelectorAll('.calendar').forEach(c => c.component?.suspend?.());
            updateContentPreservingImages(oldContent, newContent);

            for (const [id, value] of Object.entries(savedInputs)) {
                const input = newContent.querySelector('#' + id);
                if (input) input.value = value;
            }

            restoreGroupTabStates(widgetElement, groupTabStates);

            const oldHeader = widgetElement.querySelector('.widget-header');
            const newHeader = newWidget.querySelector('.widget-header');
            if (oldHeader && newHeader && oldHeader.innerHTML !== newHeader.innerHTML) {
                oldHeader.innerHTML = newHeader.innerHTML;
            }

            const callbacksIndexBefore = contentReadyCallbacks.length;

            if (widgetElement.dataset.lazyLoad && !newWidget.dataset.lazyLoad) {
                widgetElement.removeAttribute("data-lazy-load");
                await setupLoadedPlaceholder(widgetElement);
            }

            setupClocks();
            await setupCalendars();
            setupPopovers();
            setupCarousels();
            setupCollapsibleLists();
            setupCollapsibleGrids();
            setupGroups();
            setupMasonries();
            setupDynamicRelativeTime();
            setupImageFallbacks();
            setupLazyImages();
            setupTruncatedElementTitles();

            const newCallbacks = contentReadyCallbacks.splice(callbacksIndexBefore);
            for (const cb of newCallbacks) {
                cb();
            }

            restoreCollapsibleContainerStates(widgetElement, collapsibleContainerStates);
            setupPlayingProgressUpdater();
            setupPlayingThumbnailCropping();
            notifyWidgetUpdated(widgetElement);

            const widgetTopAfter = widgetElement.getBoundingClientRect().top;
            const topDelta = widgetTopAfter - widgetTopBefore;
            const userScrolledDuringRefresh = lastUserScrollIntentAt > refreshStartedAt;

            if (!userScrolledDuringRefresh && Math.abs(topDelta) > 1) {
                window.scrollBy({ top: topDelta, behavior: 'auto' });
            }
        }
    }
}

function updateContentPreservingImages(oldContent, newContent) {
    const oldImages = Array.from(oldContent.querySelectorAll('img[loading="lazy"]'));
    const newImages = Array.from(newContent.querySelectorAll('img[loading="lazy"]'));
    const imageMap = new Map();

    for (const img of oldImages) {
        if (!imageMap.has(img.src)) {
            imageMap.set(img.src, []);
        }
        imageMap.get(img.src).push(img);
    }

    for (const newImg of newImages) {
        const queue = imageMap.get(newImg.src);
        if (queue && queue.length > 0) {
            const oldImg = queue.shift();
            for (const attr of newImg.attributes) {
                if (attr.name !== 'src' && attr.name !== 'class') {
                    oldImg.setAttribute(attr.name, attr.value);
                }
            }
            newImg.replaceWith(oldImg);
        }
    }

    oldContent.replaceWith(newContent);
}

// syncWidgetUpdateInterval reconciles polling state after updateWidget swaps inner content, for widgets with a dynamic data-update-interval (e.g. speedtest).
function syncWidgetUpdateInterval(widgetElement, newWidget) {
    const newInterval = newWidget.dataset.updateInterval;

    if (newInterval === undefined) {
        return;
    }

    if (widgetElement.dataset.updateInterval === newInterval) {
        return;
    }

    widgetElement.dataset.updateInterval = newInterval;

    const ms = parseInt(newInterval, 10);
    const state = widgetPollingStates.get(widgetElement);
    if (state && !isNaN(ms) && ms > 0) {
        state.intervalMs = ms;
    }
}

function notifyWidgetUpdated(widgetElement) {
    widgetElement.dispatchEvent(new CustomEvent('dynglance:widget-updated', {
        bubbles: true,
        detail: {
            widget: widgetElement,
            widgetId: widgetElement.dataset.widgetId || null,
        },
    }));
}

function nowMs() {
    return Date.now();
}

let userScrollIntentTrackingInitialized = false;
let lastUserScrollIntentAt = 0;

function setupUserScrollIntentTracking() {
    if (userScrollIntentTrackingInitialized) {
        return;
    }

    const markUserScrollIntent = (event) => {
        if (event.type === "keydown") {
            const key = event.key;
            if (key !== "ArrowUp" && key !== "ArrowDown" && key !== "PageUp" && key !== "PageDown" && key !== "Home" && key !== "End" && key !== " ") {
                return;
            }
        }

        lastUserScrollIntentAt = nowMs();
    };

    window.addEventListener("wheel", markUserScrollIntent, { passive: true });
    window.addEventListener("touchmove", markUserScrollIntent, { passive: true });
    window.addEventListener("keydown", markUserScrollIntent, { passive: true });

    userScrollIntentTrackingInitialized = true;
}

function remainingDelayMs(intervalMs, lastRunAt) {
    if (lastRunAt == null) {
        return intervalMs;
    }

    const elapsed = nowMs() - lastRunAt;
    return elapsed >= intervalMs ? 0 : intervalMs - elapsed;
}

const widgetPollingStates = new Map();
let widgetPollingVisibilityListenerInitialized = false;

// Local playing progress updaters keyed by widget element
const playingUpdaters = new Map();

function clearPlayingUpdater(widget) {
    const state = playingUpdaters.get(widget);
    if (!state) return;
    if (state.intervalId != null) {
        clearInterval(state.intervalId);
    }
    playingUpdaters.delete(widget);
}

function formatDurationMs(ms) {
    ms = Math.max(0, Math.floor(ms));
    const totalSeconds = Math.floor(ms / 1000);
    const hours = Math.floor(totalSeconds / 3600);
    const minutes = Math.floor((totalSeconds % 3600) / 60);
    const seconds = totalSeconds % 60;

    if (hours >= 1) {
        return `${hours}:${String(minutes).padStart(2, '0')}:${String(seconds).padStart(2, '0')}`;
    }

    return `${minutes}:${String(seconds).padStart(2, '0')}`;
}

const playingSessionStates = new Map();

function _playingEstimate(state) {
    if (!state.isPlaying) return state.anchorOffset;
    return state.anchorOffset + (Date.now() - state.anchorTime);
}

function _playingRender(sess, offsetMs, durationMs) {
    const pct = durationMs > 0 ? Math.min(100, (offsetMs / durationMs) * 100) : 0;
    const fill = sess.querySelector('.playing-progress-fill');
    if (fill) fill.style.width = pct + '%';
    sess.querySelectorAll('.playing-time-pos').forEach(el => {
        el.textContent = formatDurationMs(offsetMs);
    });
}

function _playingSyncWidget(widget) {
    const DRIFT_TOLERANCE_MS = 3000;
    const sessions = widget.querySelectorAll('.playing-session[data-duration][data-offset]');
    sessions.forEach((sess, idx) => {
        const duration = Number(sess.dataset.duration || 0);
        if (!duration) return;

        const serverOffset = Number(sess.dataset.offset || 0);
        const isPlaying = sess.dataset.playing === 'true';
        const title = sess.dataset.title || '';
        // Coarse offsets lag the real position by up to a minute, so only follow them forward.
        const coarse = sess.dataset.coarse === 'true';
        const key = sess.dataset.sessionKey || (widget.dataset.widgetId + ':' + idx);

        let state = playingSessionStates.get(key);
        if (state) {
            const estimated = _playingEstimate(state);
            const drifted = coarse
                ? serverOffset > estimated || estimated - serverOffset > 65000
                : Math.abs(serverOffset - estimated) > DRIFT_TOLERANCE_MS;
            const stateChanged = state.isPlaying !== isPlaying || state.title !== title;
            if (stateChanged || drifted) {
                state.anchorOffset = serverOffset;
                state.anchorTime = Date.now();
                state.isPlaying = isPlaying;
                state.title = title;
            }
        } else {
            state = { anchorOffset: serverOffset, anchorTime: Date.now(), isPlaying, title };
            playingSessionStates.set(key, state);
        }

        _playingRender(sess, Math.min(_playingEstimate(state), duration), duration);
    });
}

function _playingTickWidget(widget) {
    const sessions = widget.querySelectorAll('.playing-session[data-duration][data-offset]');
    sessions.forEach((sess, idx) => {
        const duration = Number(sess.dataset.duration || 0);
        if (!duration) return;
        const key = sess.dataset.sessionKey || (widget.dataset.widgetId + ':' + idx);
        const state = playingSessionStates.get(key);
        if (!state) return;
        _playingRender(sess, Math.min(_playingEstimate(state), duration), duration);
    });
}

function setupPlayingProgressUpdater() {
    const widgets = document.querySelectorAll('.widget[data-update-interval]');
    const seen = new Set();

    widgets.forEach(widget => {
        seen.add(widget);
        _playingSyncWidget(widget);

        if (playingUpdaters.has(widget)) return;

        const intervalId = setInterval(() => _playingTickWidget(widget), 1000);
        playingUpdaters.set(widget, { intervalId });
    });

    Array.from(playingUpdaters.keys()).forEach(widget => {
        if (!seen.has(widget)) clearPlayingUpdater(widget);
    });

    setupPlayingThumbnailCropping();
}

function setupPlayingThumbnailCropping() {
    const imgs = document.querySelectorAll('.playing-thumbnail-img');

    imgs.forEach(img => {
        const container = img.closest('.playing-thumbnail');
        const apply = () => {
            if (!img.naturalWidth || !img.naturalHeight) {
                img.classList.remove('playing-crop');
                if (container) container.classList.remove('playing-portrait');
                return;
            }

            if (img.naturalWidth > img.naturalHeight) {
                img.classList.add('playing-crop');
                if (container) container.classList.remove('playing-portrait');
            } else if (img.naturalHeight > img.naturalWidth) {
                img.classList.remove('playing-crop');
                if (container) container.classList.add('playing-portrait');
            } else {
                img.classList.remove('playing-crop');
                if (container) container.classList.remove('playing-portrait');
            }
        };

        if (img.complete) {
            apply();
        } else {
            img.addEventListener('load', apply, { once: true });
            img.addEventListener('error', () => {
                img.classList.remove('playing-crop');
                if (container) container.classList.remove('playing-portrait');
            }, { once: true });
        }
    });
}

function clearWidgetPollingTimeout(state) {
    if (state.timeoutId != null) {
        clearTimeout(state.timeoutId);
        state.timeoutId = null;
    }
}

function clearWidgetPollingState(widget) {
    const state = widgetPollingStates.get(widget);
    if (!state) {
        return;
    }

    clearWidgetPollingTimeout(state);
    widgetPollingStates.delete(widget);
}

function scheduleWidgetPolling(state, delayMs) {
    clearWidgetPollingTimeout(state);
    state.timeoutId = setTimeout(() => {
        pollWidget(state);
    }, Math.max(0, delayMs));
}

async function pollWidget(state) {
    if (state.isFetching) {
        return;
    }

    const widget = state.widget;

    if (!widget.isConnected) {
        clearWidgetPollingState(widget);
        return;
    }

    if (document.hidden) {
        return;
    }

    state.isFetching = true;
    try {
        await updateWidget(widget);
        state.lastRunAt = nowMs();
    } finally {
        state.isFetching = false;

        if (!document.hidden && widget.isConnected) {
            scheduleWidgetPolling(state, state.intervalMs);
        }
    }
}

function registerWidgetPolling(widget, intervalMs) {
    let state = widgetPollingStates.get(widget);

    if (!state) {
        state = {
            widget,
            intervalMs,
            timeoutId: null,
            isFetching: false,
            lastRunAt: nowMs(),
        };
        widgetPollingStates.set(widget, state);
    } else {
        state.intervalMs = intervalMs;
    }

    if (!document.hidden) {
        scheduleWidgetPolling(state, remainingDelayMs(state.intervalMs, state.lastRunAt));
    }
}

function handleWidgetPollingVisibilityChange() {
    if (document.hidden) {
        widgetPollingStates.forEach((state) => {
            clearWidgetPollingTimeout(state);
        });
        return;
    }

    widgetPollingStates.forEach((state, widget) => {
        if (!widget.isConnected) {
            clearWidgetPollingState(widget);
            return;
        }

        scheduleWidgetPolling(state, remainingDelayMs(state.intervalMs, state.lastRunAt));
    });
}

function setupWidgetPolling() {
    if (!pageData.dynamicUpdateEnabled) {
        return;
    }

    const pollingWidgets = document.querySelectorAll('.widget[data-update-interval]');
    const seenWidgets = new Set();

    pollingWidgets.forEach(widget => {
        const intervalMs = parseInt(widget.dataset.updateInterval, 10);

        if (isNaN(intervalMs) || intervalMs <= 0) {
            console.error('Invalid update-interval for widget:', widget.dataset.updateInterval);
            return;
        }

        seenWidgets.add(widget);
        registerWidgetPolling(widget, intervalMs);
    });

    widgetPollingStates.forEach((state, widget) => {
        if (seenWidgets.has(widget)) {
            return;
        }

        clearWidgetPollingState(widget);
    });

    if (!widgetPollingVisibilityListenerInitialized) {
        document.addEventListener("visibilitychange", handleWidgetPollingVisibilityChange);
        widgetPollingVisibilityListenerInitialized = true;
    }
}

async function applyContentUpdate() {
    setupUserScrollIntentTracking();

    const refreshStartedAt = nowMs();
    const scrollThreshold = 100;
    const wasAtBottom = (window.innerHeight + window.scrollY) >= (document.documentElement.scrollHeight - scrollThreshold);
    const anchorWidget = Array.from(document.querySelectorAll('.widget')).find(widget => {
        const rect = widget.getBoundingClientRect();
        return rect.bottom > 0 && rect.top < window.innerHeight;
    }) || null;
    const anchorTopBefore = anchorWidget ? anchorWidget.getBoundingClientRect().top : null;
    const revisionAtStart = _sseRevision;
    const response = await fetchPageContent(pageData);
    const pageContent = response.content;
    const tempDiv = document.createElement("div");
    tempDiv.innerHTML = pageContent;
    syncCollapsibleWidgets(tempDiv);

    // Widget IDs change after a config reload, and SSE routes by ID, so a mismatch needs a full reload.
    const idsOf = root => Array.from(root.querySelectorAll('[data-widget-id]'), el => el.dataset.widgetId);
    const newIds = idsOf(tempDiv).join();
    if (newIds && newIds !== idsOf(document.getElementById('page-content')).join()) {
        window.location.reload();
        return;
    }
    const updatedDuringFetch = widget => [widget, ...widget.querySelectorAll('[data-widget-id]')]
        .some(el => (_sseWidgetRevisions.get(el.dataset.widgetId) || 0) > revisionAtStart);

    const realContainers = Array.from(document.querySelectorAll(".head-widgets, .page-column"));
    const tempContainers = Array.from(tempDiv.querySelectorAll(".head-widgets, .page-column"));

    let anyReplaced = false;
    const collapsibleStatesMap = new Map();
    const groupTabStatesMap = new Map();
    const updatedWidgets = [];

    for (let i = 0; i < Math.min(realContainers.length, tempContainers.length); i++) {
        const realWidgets = Array.from(realContainers[i].children);
        const tempWidgets = Array.from(tempContainers[i].children);

        for (let j = 0; j < Math.min(realWidgets.length, tempWidgets.length); j++) {
            const realWidget = realWidgets[j];
            const tempWidget = tempWidgets[j];

            collapsibleStatesMap.set(realWidget, getCollapsibleContainerStates(realWidget));
            groupTabStatesMap.set(realWidget, getGroupTabStates(realWidget));

            if (realWidget.dataset.updateInterval && realWidget.outerHTML !== tempWidget.outerHTML && !updatedDuringFetch(realWidget)) {
                const oldContent = realWidget.querySelector('.widget-content');
                const newContent = tempWidget.querySelector('.widget-content');

                if (oldContent && newContent) {
                    updateContentPreservingImages(oldContent, newContent);

                    const oldHeader = realWidget.querySelector('.widget-header');
                    const newHeader = tempWidget.querySelector('.widget-header');
                    if (oldHeader && newHeader && oldHeader.innerHTML !== newHeader.innerHTML) {
                        oldHeader.innerHTML = newHeader.innerHTML;
                    }

                    if (tempWidget.dataset.widgetHidden === "true") {
                        realWidget.dataset.widgetHidden = "true";
                    } else {
                        realWidget.removeAttribute("data-widget-hidden");
                    }

                    anyReplaced = true;
                    updatedWidgets.push(realWidget);
                }
            }
        }
    }

    fetchPendingWidgets(tempDiv);

    if (anyReplaced) {
        const callbacksIndexBefore = contentReadyCallbacks.length;

        for (const [widget, states] of groupTabStatesMap) {
            restoreGroupTabStates(widget, states);
        }

        setupClocks();
        setupPopovers();
        setupCarousels();
        setupCollapsibleLists();
        setupCollapsibleGrids();
        setupGroups();
        setupMasonries();
        setupImageFallbacks();
        setupLazyImages();
        setupTruncatedElementTitles();
        setupPlayingThumbnailCropping();

        const newCallbacks = contentReadyCallbacks.splice(callbacksIndexBefore);
        for (const cb of newCallbacks) {
            cb();
        }

        for (const [widget, states] of collapsibleStatesMap) {
            restoreCollapsibleContainerStates(widget, states);
        }

        setupPlayingProgressUpdater();
        for (const widget of updatedWidgets) {
            notifyWidgetUpdated(widget);
        }

        const userScrolledDuringRefresh = lastUserScrollIntentAt > refreshStartedAt;

        if (!userScrolledDuringRefresh) {
            if (wasAtBottom) {
                const maxScroll = Math.max(0, document.documentElement.scrollHeight - window.innerHeight);
                if (Math.abs(window.scrollY - maxScroll) > 1) {
                    window.scrollTo({ top: maxScroll, behavior: 'auto' });
                }
            } else if (anchorWidget && anchorTopBefore != null) {
                const anchorTopAfter = anchorWidget.getBoundingClientRect().top;
                const topDelta = anchorTopAfter - anchorTopBefore;
                if (Math.abs(topDelta) > 1) {
                    window.scrollBy({ top: topDelta, behavior: 'auto' });
                }
            }
        }
    }
}

let pollingTimeout = null;
let isPollingFetchInProgress = false;
let pageLastPollAt = null;
let pagePollingVisibilityListenerInitialized = false;

function clearPagePollingTimeout() {
    if (pollingTimeout != null) {
        clearTimeout(pollingTimeout);
        pollingTimeout = null;
    }
}

function schedulePagePoll(poll, delayMs) {
    clearPagePollingTimeout();
    pollingTimeout = setTimeout(poll, Math.max(0, delayMs));
}

function startPolling() {
    if (!pageData.updateInterval || pageData.updateInterval <= 0) return;

    const poll = async () => {
        if (isPollingFetchInProgress) return;

        clearPagePollingTimeout();

        if (document.hidden) {
            return;
        }

        isPollingFetchInProgress = true;
        try {
            await applyContentUpdate();
            pageLastPollAt = nowMs();
        } finally {
            isPollingFetchInProgress = false;
            if (!document.hidden) {
                schedulePagePoll(poll, pageData.updateInterval);
            }
        }
    };

    const handlePagePollingVisibilityChange = () => {
        if (document.hidden) {
            clearPagePollingTimeout();
        } else {
            if (pageLastPollAt == null) {
                poll();
                return;
            }

            schedulePagePoll(poll, remainingDelayMs(pageData.updateInterval, pageLastPollAt));
        }
    };

    if (!pagePollingVisibilityListenerInitialized) {
        document.addEventListener("visibilitychange", handlePagePollingVisibilityChange);
        pagePollingVisibilityListenerInitialized = true;
    }

    poll();
}

window.dynglanceRefreshWidget = async function(widgetId) {
    const widget = document.querySelector(`.widget[data-widget-id="${widgetId}"]`);
    if (widget) {
        await updateWidget(widget);
        return;
    }

    _dynglanceFetchAndApplyWidget(widgetId);
};

function _dynglanceFetchAndApplyWidget(widgetId) {
    const url = `${pageData.baseURL}/api/widgets/${widgetId}/content/`;
    fetch(url, { credentials: 'include' })
        .then(r => r.ok ? r.text() : Promise.reject(r.status))
        .then(html => _applyWidgetUpdate(widgetId, html))
        .catch(err => console.error('Widget refresh failed', widgetId, err));
}

function _applyWidgetUpdate(widgetId, html) {
    const target = document.querySelector(`.widget[data-widget-id="${widgetId}"]`);
    if (!target) return;
    _sseWidgetRevisions.set(String(widgetId), ++_sseRevision);

    const collapsibleContainerStates = getCollapsibleContainerStates(target);
    const groupTabStates = getGroupTabStates(target);
    const htmlElem = document.documentElement;
    const prevAnchor = htmlElem.style.overflowAnchor;
    htmlElem.style.overflowAnchor = 'none';

    try {
        target.querySelectorAll('.calendar').forEach(c => c.component?.suspend?.());
        unwrapMasonries(target);
        // The server sends an empty to-do shell that the browser fills in, so a morph would blank the list.
        Idiomorph.morph(target, html, {
            morphStyle: 'outerHTML',
            callbacks: {
                beforeNodeMorphed: (oldNode, newNode) => !(oldNode.classList?.contains('widget-type-to-do')
                    && oldNode.dataset.widgetId === newNode.dataset?.widgetId),
            },
        });

        const liveTarget = document.querySelector(`.widget[data-widget-id="${widgetId}"]`);
        if (!liveTarget) return;

        setupCollapsibleLists();
        setupCollapsibleGrids();

        if (collapsibleContainerStates?.length) {
            restoreCollapsibleContainerStates(liveTarget, collapsibleContainerStates);
        }

        const lazyImages = liveTarget.querySelectorAll('img[loading=lazy]');
        for (let i = 0; i < lazyImages.length; i++) {
            const img = lazyImages[i];
            if (img.complete && img.naturalHeight > 0) {
                img.classList.add('cached', 'finished-transition');
                img.dataset.lazyInitialized = 'true';
            }
        }

        restoreGroupTabStates(liveTarget, groupTabStates);

        const groupContents = liveTarget.querySelectorAll('.widget-group-content');
        for (let i = 0; i < groupContents.length; i++) {
            groupContents[i].style.animation = 'none';
        }

        _runPostSettleSetup();
        notifyWidgetUpdated(liveTarget);

    } finally {
        htmlElem.style.overflowAnchor = prevAnchor;
    }
}

function _runPostSettleSetup() {
    setupClocks();
    setupCalendars();
    setupPopovers();
    setupCarousels();
    setupGroups();
    setupMasonries();
    setupDynamicRelativeTime();
    setupImageFallbacks();
    setupLazyImages();
    setupTruncatedElementTitles();
    setupPlayingProgressUpdater();
    setupPlayingThumbnailCropping();
}

let _sseSource = null;
let _intentionallyClosed = false;
let _sseRevision = 0;
const _sseWidgetRevisions = new Map();

function _closeSSE() {
    if (_sseSource) {
        _intentionallyClosed = true;
        _sseSource.close();
        _sseSource = null;
    }
}

function _initSSE() {
    if (!pageData.dynamicUpdateEnabled) {
        return;
    }

    const url = `${pageData.baseURL}/api/sse/updates`;
    _sseSource = new EventSource(url, { withCredentials: true });

    _sseSource.addEventListener('widget-update', function(event) {
        try {
            const data = JSON.parse(event.data);
            _applyWidgetUpdate(data.widgetId, data.html);
        } catch (e) {
            console.error('SSE parse error', e);
        }
    });

    _sseSource.onopen = function() {
        _sseUpRetried = false;
        if (!_sseLost) return;
        _sseLost = false;
        _sseFailures = 0;
        _setSSEBanner(false);
        applyContentUpdate().catch(err => console.error('Content refresh after reconnect failed', err));
    };

    _sseSource.onerror = function() {
        if (_intentionallyClosed) {
            return;
        }
        _sseLost = true;
        if (!_sseBannerTimer && !document.querySelector('.live-updates-banner')) {
            _sseBannerTimer = setTimeout(() => _setSSEBanner(true), 5000);
        }
        if (this.readyState === EventSource.CLOSED) {
            this.close();
            _recoverSSE();
        }
    };
}

let _sseLost = false;
let _sseFailures = 0;
let _sseUpRetried = false;
let _sseBannerTimer = null;

function _setSSEBanner(show) {
    clearTimeout(_sseBannerTimer);
    _sseBannerTimer = null;
    const banner = document.querySelector('.live-updates-banner');
    if (!show || banner) {
        if (!show) banner?.remove();
        return;
    }
    const el = document.createElement('div');
    el.className = 'live-updates-banner';
    el.setAttribute('role', 'status');
    el.textContent = 'Live updates paused. Reconnecting…';
    document.body.appendChild(el);
}

// A closed stream can mean a gateway error or an expired session, so probe the origin before deciding.
function _recoverSSE() {
    fetch(`${pageData.baseURL}/api/healthz`, { cache: 'no-store' })
        .then(r => r.ok, () => false)
        .then(up => {
            if (up) {
                // Origin is up but the stream keeps closing, so reload to let the server redirect to login.
                if (_sseUpRetried) return window.location.reload();
                _sseUpRetried = true;
                return _initSSE();
            }
            _sseUpRetried = false;
            setTimeout(_recoverSSE, Math.min(30000, 1000 * 2 ** _sseFailures++));
        });
}

window.addEventListener('beforeunload', _closeSSE);

window.dynglanceSetupPopovers = setupPopovers;

// The server doesn't wait for slow widgets: it sends a placeholder or the last content and lists
// the widgets still loading. Each is fetched on its own and swapped in when it's ready.
function fetchPendingWidgets(content) {
    const ids = new Set(content.querySelector('[data-pending-widgets]')?.dataset.pendingWidgets.split(','));
    content.querySelectorAll('.widget[data-lazy-load]').forEach(widget => ids.add(widget.dataset.widgetId));
    ids.forEach(id => {
        const widget = document.querySelector(`#page-content .widget[data-widget-id="${id}"]`);
        if (widget) updateWidget(widget);
    });
}

setupPage().then(() => {
    startPolling();
    setupWidgetPolling();
    fetchPendingWidgets(document.getElementById('page-content'));
});
