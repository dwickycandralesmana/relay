const panel = document.createElement('div');
panel.className = 'search-select-panel';
panel.setAttribute('popover', 'manual');
panel.innerHTML = `
    <input type="search" role="combobox" aria-expanded="true" aria-controls="search-select-options"
        aria-autocomplete="list" autocomplete="off" placeholder="Search options…">
    <ul id="search-select-options" role="listbox"></ul>
    <div class="search-select-empty" role="status" hidden>No matching options</div>`;

const search = panel.querySelector('input');
const list = panel.querySelector('ul');
const empty = panel.querySelector('[role="status"]');
const buttons = new WeakMap();
let active;
let options = [];
let highlighted = -1;

function close(restoreFocus = false) {
    if (!active) return;
    const { button } = active;
    active = undefined;
    if (panel.matches(':popover-open')) panel.hidePopover();
    button.setAttribute('aria-expanded', 'false');
    if (restoreFocus && button.isConnected) button.focus();
}

function highlight(index) {
    list.children[highlighted]?.classList.remove('highlighted');
    highlighted = index;
    const item = list.children[index];
    if (item) {
        item.classList.add('highlighted');
        search.setAttribute('aria-activedescendant', item.id);
        item.scrollIntoView({ block: 'nearest' });
    } else search.removeAttribute('aria-activedescendant');
}

function renderOptions(query = '') {
    const term = query.trim().toLocaleLowerCase();
    const { select, choices } = active;
    const native = [...select.options].filter((option) => !option.disabled);
    options = (choices ? [
        ...native.filter((option) => !option.value),
        ...choices,
    ] : native).filter((option) => option.label.toLocaleLowerCase().includes(term));
    const items = options.map((option, index) => {
        const li = document.createElement('li');
        li.id = `search-select-option-${index}`;
        li.dataset.option = index;
        li.setAttribute('role', 'option');
        li.setAttribute('aria-selected', String(option.value === select.value));
        li.textContent = option.label;
        return li;
    });
    list.replaceChildren(...items);
    empty.hidden = items.length > 0;
    highlighted = -1;
    highlight(query ? (items.length ? 0 : -1) : options.findIndex((option) => option.value === select.value));
}

function place() {
    const { button } = active;
    const rect = button.getBoundingClientRect();
    const margin = 8;
    const width = Math.min(Math.max(rect.width, 200), window.innerWidth - margin * 2);
    panel.style.width = `${width}px`;
    panel.style.left = `${Math.max(margin, Math.min(rect.left, window.innerWidth - width - margin))}px`;
    const below = window.innerHeight - rect.bottom - margin;
    const above = rect.top - margin;
    if (below < Math.min(panel.scrollHeight + 8, 240) && above > below) {
        panel.style.top = 'auto';
        panel.style.bottom = `${window.innerHeight - rect.top + 4}px`;
        panel.style.maxHeight = `${above}px`;
    } else {
        panel.style.bottom = 'auto';
        panel.style.top = `${rect.bottom + 4}px`;
        panel.style.maxHeight = `${below}px`;
    }
}

function choose(index) {
    const option = options[index];
    if (!option || !active) return;
    const { select } = active;
    if (![...select.options].some((item) => item.value === option.value)) {
        if (active.choices && select.options.length > 1) select.remove(1);
        select.add(new Option(option.label, option.value));
    }
    const changed = select.value !== option.value;
    select.value = option.value;
    close(true);
    if (changed) select.dispatchEvent(new Event('change', { bubbles: true }));
}

search.addEventListener('input', () => {
    renderOptions(search.value);
    place();
});
search.addEventListener('keydown', (event) => {
    if (event.key === 'Tab') {
        close(true);
        return;
    }
    if (!['Escape', 'Enter', 'ArrowDown', 'ArrowUp'].includes(event.key)) return;
    event.preventDefault();
    event.stopPropagation();
    if (event.key === 'Escape') close(true);
    else if (event.key === 'Enter') choose(highlighted);
    else if (options.length) {
        const index = event.key === 'ArrowDown'
            ? Math.min(highlighted + 1, options.length - 1)
            : highlighted <= 0 ? options.length - 1 : highlighted - 1;
        highlight(index);
    }
});
list.addEventListener('pointerdown', (event) => {
    if (event.pointerType === 'mouse') event.preventDefault();
});
list.addEventListener('click', (event) => {
    const item = event.target.closest('[data-option]');
    if (item) choose(Number(item.dataset.option));
});
document.addEventListener('pointerdown', (event) => {
    if (active && !panel.contains(event.target) && !active.button.contains(event.target)) close();
});
document.addEventListener('focusin', (event) => {
    if (active && !panel.contains(event.target) && event.target !== active.button) close();
});
document.addEventListener('close', (event) => {
    if (active && event.target.contains(active.button)) close();
}, true);
window.addEventListener('resize', () => { if (active) place(); });
window.addEventListener('scroll', (event) => {
    if (active && !panel.contains(event.target)) place();
}, true);

export function searchableSelect(select, choices) {
    if (!select) return;
    if (typeof panel.showPopover !== 'function') {
        if (choices) {
            const value = select.value;
            select.replaceChildren(select.options[0], ...choices.map((item) => new Option(item.label, item.value)));
            select.value = value;
        }
        return;
    }
    if (!buttons.has(select)) {
        const button = document.createElement('button');
        button.type = 'button';
        button.className = 'select-button';
        button.setAttribute('aria-haspopup', 'listbox');
        button.setAttribute('aria-expanded', 'false');
        const wrapper = select.parentElement;
        const labelText = [...(select.labels?.[0]?.childNodes ?? [])].filter((node) => node.nodeType === Node.TEXT_NODE)
            .map((node) => node.textContent.trim()).filter(Boolean).join(' ');
        const label = select.getAttribute('aria-label') || labelText || 'Options';

        function update() {
            const value = select.selectedOptions[0]?.label ?? '';
            button.textContent = value;
            button.disabled = select.disabled;
            button.setAttribute('aria-label', value ? `${label}: ${value}` : label);
        }

        button.addEventListener('click', () => {
            if (active?.select === select) {
                close(true);
                return;
            }
            close();
            active = { select, button, choices };
            button.setAttribute('aria-expanded', 'true');
            search.setAttribute('aria-label', `Search ${label.toLocaleLowerCase()}`);
            list.setAttribute('aria-label', label);
            search.value = '';
            (select.closest('dialog') ?? document.body).append(panel);
            panel.style.maxHeight = '';
            panel.showPopover();
            renderOptions();
            place();
            search.focus();
        });

        select.hidden = true;
        wrapper.append(button);
        select.addEventListener('change', update);
        buttons.set(select, update);
    }
    buttons.get(select)();
}
