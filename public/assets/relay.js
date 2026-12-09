import { searchableSelect } from "./search-select.js";

const paths = {
    sync: '<path d="M4 10a8 8 0 0 1 13-4l3 3m0-5v5h-5M20 14a8 8 0 0 1-13 4l-3-3m0 5v-5h5"/>',
    database: '<ellipse cx="12" cy="5" rx="8" ry="3"/><path d="M4 5v14c0 1.7 3.6 3 8 3s8-1.3 8-3V5M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3"/>',
    plus: '<path d="M12 5v14M5 12h14"/>',
    'circle-help': '<circle cx="12" cy="12" r="9"/><path d="M9.1 9a3 3 0 0 1 5.9.5c0 2-3 2.5-3 4.3m0 3.2h.01"/>',
    panels: '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M9 4v16"/>',
    'chevron-right': '<path d="m9 6 6 6-6 6"/>',
    'chevron-left': '<path d="m15 6-6 6 6 6"/>',
    'arrow-right': '<path d="M4 12h15m-6-6 6 6-6 6"/>',
    swap: '<path d="M4 8h15m-4-4 4 4-4 4M20 16H5m4-4-4 4 4 4"/>',
    table: '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 9h18m-18 5h18M10 9v11"/>',
    compare: '<path d="M4 7h16M4 12h16M4 17h16"/><circle cx="8" cy="7" r="2" fill="currentColor"/><circle cx="15" cy="12" r="2" fill="currentColor"/><circle cx="10" cy="17" r="2" fill="currentColor"/>',
    'list-checks': '<path d="m3 6 2 2 3-4m-5 11 2 2 3-4m4-6h9m-9 9h9"/>',
    x: '<path d="m6 6 12 12M18 6 6 18"/>',
    pencil: '<path d="m14 6 4 4M4 20l4-.8L20 7l-4-4L4.8 15z"/>',
    minus: '<path d="M5 12h14"/>',
    check: '<path d="m5 12 4 4L19 6"/>',
    layers: '<path d="m12 3 9 5-9 5-9-5 9-5Zm-9 9 9 5 9-5M3 16l9 5 9-5"/>',
};

const icon = (name) => `<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.65" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">${paths[name] ?? ''}</svg>`;
const $ = (id) => document.getElementById(id);
const esc = (value) => String(value ?? '').replace(/[&<>"']/g, (char) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
})[char]);
const option = (value, label) => `<option value="${esc(value)}">${esc(label)}</option>`;
const labels = { insert: 'Insert', update: 'Update', delete: 'Delete', same: 'Unchanged' };
const opIcon = { insert: 'plus', update: 'pencil', delete: 'minus', same: 'check' };
const actions = ['insert', 'update', 'delete'];
const sides = ['source', 'target'];
const rowHeight = 34;
const rowBatchSize = 96;
const minColumnWidth = 52;
const maxColumnWidth = 1440;
const format = new Intl.NumberFormat('en');
const plural = (count, word) => `${format.format(count)} ${word}${count === 1 ? '' : 's'}`;
const endpoints = {
    source: { id: '', database: '', databases: [], loading: false },
    target: { id: '', database: '', databases: [], loading: false },
};

let connections = [];
let mapping = [];
let presetOperations = new Map();
let available = { source: [], target: [] };
let revision = 0;
let mappingLoading = false;
let preview = null;
let previewLoading = false;
let currentView = 'sync';
let currentTable = 0;
let filter = 'all';
let rowSearch = '';
let rowSearchTimeout;
let changedColumnsOnly = false;
let gridFrame = 0;
let enabled = [];
let showIdentical = true;
let onlySelected = false;
let linkedScroll = true;
const mirroredScroll = new WeakMap();
const mirroredTop = new WeakMap();
let excluded = new Map();
let previewRows = [];
let visiblePreviewRows = [];
let rowWindow = null;
const columnWidths = new Map();
let resizingColumn = null;
let rowPointer = null;
let highlightedRows = [];
let compareJob = null;
let dialogBusy = false;

document.querySelectorAll('[data-icon]').forEach((element) => {
    element.innerHTML = icon(element.dataset.icon);
});

async function api(path, method = 'GET', body, asText = false, signal) {
    const response = await fetch('/api' + path, {
        method,
        signal,
        headers: {
            'Accept': asText ? 'text/plain' : 'application/json',
            'Content-Type': 'application/json',
            'X-CSRF-TOKEN': document.querySelector('meta[name="csrf-token"]').content,
        },
        body: body === undefined ? undefined : JSON.stringify(body),
    });
    if (response.ok && asText) return response.text();
    const data = await response.json().catch(() => ({}));
    if (!response.ok) {
        const message = Object.values(data.errors ?? {}).flat().join('\n') || data.message || 'The request could not be completed.';
        throw Object.assign(new Error(message), { status: response.status });
    }
    return data;
}

async function waitForJob(token, onProgress, current = () => true) {
    while (current()) {
        const job = await api(`/sync/jobs/${token}`);
        if (!current()) return null;
        if (job.state === 'ready') return job.result;
        if (job.state === 'failed') {
            throw Object.assign(new Error(job.message), { status: job.code });
        }
        onProgress(progressLabel(job.progress));
        await new Promise((resolve) => window.setTimeout(resolve, 650));
    }
    return null;
}

function progressLabel(progress) {
    if (!progress?.stage) return 'Preparing…';
    const table = progress.name ? ` · ${progress.table}/${progress.tables} · ${progress.name}` : '';
    const rows = progress.rows ? ` · ${plural(progress.rows, 'row')}` : '';
    return progress.stage + table + rows;
}

function notice(message = '', success = false) {
    $('notice').hidden = !message;
    $('notice').textContent = message;
    $('notice').classList.toggle('success', success);
}

function dialogStatus(message, kind = '') {
    const status = $('dialog-status');
    status.hidden = !message;
    status.textContent = message;
    status.className = `dialog-status ${kind}`;
}

function showDialog(title, description, body, wide = false) {
    $('dialog-title').textContent = title;
    $('dialog-description').textContent = description;
    $('dialog-body').innerHTML = body;
    $('dialog').classList.toggle('wide', wide);
    if (!$('dialog').open) {
        $('dialog').showModal();
    }
}

function closeDialog() {
    if (!dialogBusy) $('dialog').close();
}

function setDialogBusy(busy) {
    dialogBusy = busy;
    $('close-dialog').disabled = busy;
}

const cancelButton = '<button class="button secondary" type="button" data-cancel>Cancel</button>';
$('close-dialog').addEventListener('click', closeDialog);
$('dialog').addEventListener('cancel', (event) => { if (dialogBusy) event.preventDefault(); });
$('dialog-body').addEventListener('click', (event) => { if (event.target.closest('[data-cancel]')) closeDialog(); });

function driverLabel(connection) {
    return connection.driver === 'mysql' ? 'MySQL / MariaDB' : 'SQLite';
}

function renderConnections() {
    $('saved-list').innerHTML = connections.map((connection) => `
        <button class="saved-item" data-connection="${connection.id}" title="${esc(connection.name)}">
            <i class="saved-dot"></i><span>${esc(connection.name)}</span>
        </button>`).join('');
    $('connection-cards').innerHTML = connections.map((connection) => `
        <article class="connection-card">
            <div class="endpoint-heading">
                <span class="endpoint-icon">${icon('database')}</span>
                <div><h2>${esc(connection.name)}</h2><p>${driverLabel(connection)}${connection.is_demo ? ' · Demo' : ''}</p></div>
            </div>
            <p>${esc(connection.driver === 'mysql' ? `${connection.host}:${connection.port}` : connection.path)}</p>
            <div class="connection-card-actions">
                <button class="button secondary" data-connection="${connection.id}">${connection.is_demo ? 'View connection' : 'Edit'}</button>
                <button class="button danger-outline" data-connection="${connection.id}" data-connection-action="remove" aria-label="Remove ${esc(connection.name)}">Remove</button>
            </div>
        </article>`).join('') || '<div class="results empty"><strong>No saved connections</strong><p>Add a connection to start comparing databases.</p></div>';
    sides.forEach(renderEndpoint);
}

function renderEndpoint(side) {
    const state = endpoints[side];
    const select = $(side + '-connection');
    const database = $(side + '-database');
    select.innerHTML = option('', 'Select connection') + connections.map((item) => option(item.id, item.name)).join('');
    select.value = state.id;
    database.innerHTML = option('', state.loading ? 'Loading databases…' : 'Select database') + state.databases.map((name) => option(name, name)).join('');
    database.value = state.database;
    database.disabled = state.loading || !state.databases.length;
    searchableSelect(select);
    searchableSelect(database);
}

async function chooseConnection(side, id, preferred = '') {
    const state = { id, database: '', databases: [], loading: !!id };
    endpoints[side] = state;
    renderEndpoint(side);
    if (!id) return;
    try {
        const databases = await api(`/connections/${id}/databases`);
        if (endpoints[side] !== state) return;
        state.databases = databases;
        state.database = databases.includes(preferred) ? preferred : databases.length === 1 ? databases[0] : '';
    } catch (error) {
        if (endpoints[side] === state) notice(error.message);
    } finally {
        if (endpoints[side] === state) {
            state.loading = false;
            renderEndpoint(side);
        }
    }
}

function resetPreview() {
    const previous = compareJob ?? preview?.token;
    revision++;
    preview = null;
    previewLoading = false;
    currentTable = 0;
    filter = 'all';
    rowSearch = '';
    enabled = [];
    excluded = new Map();
    resetRowWindow();
    resizingColumn = null;
    $('results').classList.remove('resizing-columns');
    compareJob = null;
    if (previous) void api(`/sync/jobs/${previous}`, 'DELETE').catch(() => {});
    renderPreview();
}

function renderMapping() {
    const summary = $('mapping-summary');
    if (mappingLoading) summary.textContent = 'Loading tables…';
    else if (mapping.length === 1) summary.textContent = `${mapping[0].source} → ${mapping[0].target}`;
    else if (mapping.length) summary.textContent = `${plural(mapping.length, 'table')} selected`;
    else if (available.source.length && available.target.length) summary.textContent = 'Choose tables to ' + (currentView === 'transfer' ? 'transfer' : 'compare');
    else if (sides.every((side) => endpoints[side].database)) summary.textContent = 'No eligible tables to map';
    else summary.textContent = 'Select source and destination';
    $('swap').disabled = sides.some((side) => endpoints[side].loading) || !sides.some((side) => endpoints[side].id);
    $('edit-mapping').disabled = mappingLoading || !available.source.length || !available.target.length;
    const configured = mapping.filter((pair) => pair.columns || pair.filter).length;
    if (configured && !mappingLoading && currentView !== 'transfer') summary.textContent += ` · ${configured} configured`;
    $('configure-columns').disabled = mappingLoading || !mapping.length;
    $('compare').disabled = previewLoading || mappingLoading || !mapping.length;
    $('open-transfer').disabled = mappingLoading || !mapping.length;
}

async function loadMapping(preferred) {
    resetPreview();
    const ticket = revision;
    mapping = [];
    available = { source: [], target: [] };
    mappingLoading = sides.every((side) => endpoints[side].id && endpoints[side].database);
    renderMapping();
    if (!mappingLoading) return;
    try {
        const [source, target] = await Promise.all(sides.map((side) => {
            const { id, database } = endpoints[side];
            return api(`/connections/${id}/tables?database=${encodeURIComponent(database)}`);
        }));
        if (ticket !== revision) return;
        available = { source, target };
        const matches = source.filter((table) => target.includes(table));
        if (preferred) {
            mapping = preferred.filter((item) => source.includes(item.source) && target.includes(item.target));
        } else if (matches.length === 1) {
            mapping = [{ source: matches[0], target: matches[0] }];
        }
    } catch (error) {
        if (ticket === revision) notice(error.message);
    } finally {
        if (ticket === revision) {
            mappingLoading = false;
            renderMapping();
        }
    }
}

for (const side of sides) {
    $(side + '-connection').addEventListener('change', async (event) => {
        notice();
        presetOperations.clear();
        const pending = chooseConnection(side, event.target.value);
        await loadMapping();
        await pending;
        await loadMapping();
    });
    $(side + '-database').addEventListener('change', (event) => {
        notice();
        presetOperations.clear();
        endpoints[side].database = event.target.value;
        void loadMapping();
    });
}

$('swap').addEventListener('click', () => {
    notice();
    presetOperations.clear();
    [endpoints.source, endpoints.target] = [endpoints.target, endpoints.source];
    sides.forEach(renderEndpoint);
    void loadMapping(mapping.map((item) => ({ source: item.target, target: item.source })));
});

$('edit-mapping').addEventListener('click', () => {
    const chosen = new Map(mapping.map((item) => [item.source, item]));
    const destinations = new Set(available.target);
    const targetChoices = available.target.map((name) => ({ value: name, label: name }));
    const choices = available.source.map((source, index) => {
        const target = chosen.get(source)?.target ?? (destinations.has(source) ? source : '');
        const options = option('', 'Select destination table') + (target ? option(target, target) : '');
        return `<tr><td><input type="checkbox" aria-label="Include ${esc(source)}" data-map-check="${index}" ${chosen.has(source) ? 'checked' : ''}></td>
            <td>${esc(source)}</td><td><span class="select"><select aria-label="Destination for ${esc(source)}" data-map-target="${index}" data-default="${esc(target)}">${options}</select></span></td></tr>`;
    }).join('');
    showDialog('Configure table mapping', 'Use the dropdowns to match source and destination tables.', `
        <form id="mapping-form">
            <label>Search tables <input type="search" id="search-mappings" placeholder="Search source or destination…" autocomplete="off"></label>
            <div class="mapping-dialog" id="mapping-scroll"><table><thead><tr>
                <th><label class="check-label"><input type="checkbox" id="select-all-mappings"><span id="select-mappings-label">Select all</span></label></th>
                <th>Source table</th><th>Destination table</th>
            </tr></thead><tbody>${choices}<tr id="no-matching-tables" hidden><td colspan="3" role="status">No matching tables.</td></tr></tbody></table></div>
            <div class="dialog-status" id="dialog-status" role="status" hidden></div>
            <div class="dialog-actions">${cancelButton}<button class="button primary">Save mapping</button></div>
        </form>`, true);
    const form = $('mapping-form');
    const checks = [...form.querySelectorAll('[data-map-check]')];
    const targets = [...form.querySelectorAll('[data-map-target]')];
    const rows = checks.map((check) => check.closest('tr'));
    const sourceNames = available.source.map((name) => name.toLowerCase());
    const search = $('search-mappings');
    const selectAll = $('select-all-mappings');
    const updateSelectAll = () => {
        const visible = checks.filter((_, index) => !rows[index].hidden);
        const eligible = visible.filter((check) => targets[Number(check.dataset.mapCheck)].value);
        const selected = visible.some((check) => check.checked);
        selectAll.checked = eligible.length > 0 && eligible.every((check) => check.checked);
        selectAll.indeterminate = selected && !selectAll.checked;
        selectAll.disabled = eligible.length === 0 && !selected;
    };
    const filterRows = () => {
        const query = search.value.trim().toLowerCase();
        rows.forEach((row, index) => {
            row.hidden = !sourceNames[index].includes(query) && !targets[index].value.toLowerCase().includes(query);
        });
        $('no-matching-tables').hidden = rows.some((row) => !row.hidden);
        $('select-mappings-label').textContent = query ? 'Select shown' : 'Select all';
        updateSelectAll();
    };

    selectAll.addEventListener('change', () => {
        checks.forEach((check, index) => {
            if (!rows[index].hidden) check.checked = selectAll.checked && !!targets[index].value;
        });
        updateSelectAll();
    });
    search.addEventListener('input', () => {
        filterRows();
        $('mapping-scroll').scrollTop = 0;
    });
    search.addEventListener('keydown', (event) => {
        if (event.key === 'Enter' && !event.isComposing) event.preventDefault();
    });
    checks.forEach((check) => check.addEventListener('change', updateSelectAll));
    targets.forEach((select) => {
        select.value = select.dataset.default;
        searchableSelect(select, targetChoices);
        select.addEventListener('change', () => {
            checks[Number(select.dataset.mapTarget)].checked = !!select.value;
            filterRows();
        });
    });
    filterRows();
    search.focus();
    form.addEventListener('submit', (event) => {
        event.preventDefault();
        const selected = checks.filter((check) => check.checked).map((check) => ({
            source: available.source[Number(check.dataset.mapCheck)],
            target: targets[Number(check.dataset.mapCheck)].value,
        }));
        if (!selected.length) {
            dialogStatus('Select at least one source table.', 'error');
            return;
        }
        const missing = selected.find((item) => !item.target);
        if (missing) {
            dialogStatus(`Choose a destination table for ${missing.source}.`, 'error');
            return;
        }
        const destinations = new Set();
        for (const pair of selected) {
            if (destinations.has(pair.target)) {
                dialogStatus(`Destination table ${pair.target} is selected more than once.`, 'error');
                return;
            }
            destinations.add(pair.target);
        }
        mapping = selected.map((pair) => {
            const previous = chosen.get(pair.source);
            return previous?.target === pair.target ? previous : pair;
        });
        resetPreview();
        renderMapping();
        closeDialog();
    });
});

$('configure-columns').addEventListener('click', () => {
    const settings = mapping.map((pair) => ({ ...pair }));
    const pairs = settings.map((pair, index) => option(index, `${pair.source} → ${pair.target}`));
    showDialog('Columns & filter', 'Choose the columns to sync and optionally limit the rows in a table.', `
        <form id="column-form">
            <label>Mapped table <span class="select"><select id="column-table">${pairs.join('')}</select></span></label>
            <div id="column-settings"></div>
            <div class="dialog-status" id="dialog-status" role="status" hidden></div>
            <div class="dialog-actions">${cancelButton}<button class="button primary" id="save-columns" disabled>Save settings</button></div>
        </form>`, true);
    const form = $('column-form');
    const tablePicker = $('column-table');
    const panel = $('column-settings');
    const submit = $('save-columns');
    let active = preview ? currentTable : 0;
    let options = [];
    let selected = new Set();
    let request = 0;
    tablePicker.value = String(active);
    searchableSelect(tablePicker);

    function saveTable() {
        if (!options.length) return true;
        if (!selected.size) {
            dialogStatus('Select at least one column to sync.', 'error');
            return false;
        }
        const pair = settings[active];
        if (selected.size === options.length) delete pair.columns;
        else pair.columns = options.filter(({name}) => selected.has(name)).map(({name}) => name);
        if (!$('filter-rows').checked) {
            delete pair.filter;
            return true;
        }
        const column = $('scope-column').value;
        const mode = $('scope-mode').value;
        const from = $('scope-from').value;
        const before = $('scope-before').value;
        if (!column || (mode === 'range' && !from && !before)) {
            dialogStatus('Choose a filter column and enter at least one range bound.', 'error');
            return false;
        }
        pair.filter = mode === 'equals'
            ? { column, mode, value: $('scope-value').value }
            : { column, mode, from, before };
        return true;
    }

    async function showTable() {
        const ticket = ++request;
        submit.disabled = true;
        options = [];
        panel.innerHTML = '<p class="dialog-status" role="status">Loading columns…</p>';
        dialogStatus('');
        const pair = settings[active];
        try {
            const columns = await api('/sync/columns', 'POST', { ...syncSetup(), tables: [pair] });
            if (ticket !== request || !panel.isConnected || !$('dialog').open) return;
            options = columns;
            selected = new Set(options.filter((col) => col.key || !pair.columns || pair.columns.includes(col.name)).map((col) => col.name));
            panel.innerHTML = `
                <div class="column-settings-section">
                    <div class="column-search">
                        <label>Columns to sync <input id="search-columns" type="search" placeholder="Search columns" autocomplete="off"></label>
                        <label class="check-label"><input type="checkbox" id="select-columns">Select visible columns</label>
                    </div>
                    <div class="column-list" id="column-options"></div>
                    <small id="column-count"></small>
                </div>
                <div class="column-settings-section scope-settings">
                    <label class="check-label"><input type="checkbox" id="filter-rows" ${pair.filter ? 'checked' : ''}>Filter rows</label>
                    <p>Full data by default. An enabled filter applies to both Source and Destination.</p>
                    <div id="scope-fields">
                        <div class="field-row">
                            <label>Filter column <span class="select"><select id="scope-column">${options.map((col) => option(col.name, col.name)).join('')}</select></span></label>
                            <label>Condition <span class="select"><select id="scope-mode">${option('equals', 'Equals')}${option('range', 'Range')}</select></span></label>
                        </div>
                        <label id="scope-equal">Value <input type="text" id="scope-value" autocomplete="off"></label>
                        <div class="field-row" id="scope-range">
                            <label>From (inclusive) <input type="text" id="scope-from" placeholder="e.g. 2026-12-01" autocomplete="off"></label>
                            <label>Before (exclusive) <input type="text" id="scope-before" placeholder="e.g. 2027-01-01" autocomplete="off"></label>
                        </div>
                    </div>
                </div>`;
            if (pair.filter) $('scope-column').value = pair.filter.column;
            $('scope-mode').value = pair.filter?.mode ?? 'equals';
            $('scope-value').value = pair.filter?.value ?? '';
            $('scope-from').value = pair.filter?.from ?? '';
            $('scope-before').value = pair.filter?.before ?? '';
            searchableSelect($('scope-column'));
            searchableSelect($('scope-mode'));

            const search = $('search-columns');
            const all = $('select-columns');
            const list = $('column-options');
            const shown = () => options.filter((col) => col.name.toLowerCase().includes(search.value.trim().toLowerCase()));
            function renderChoices() {
                const matches = shown();
                const editable = matches.filter((col) => !col.key);
                const included = editable.filter((col) => selected.has(col.name)).length;
                all.disabled = editable.length === 0;
                all.checked = included > 0 && included === editable.length;
                all.indeterminate = included > 0 && included < editable.length;
                list.innerHTML = matches.map((col) => `
                    <label class="column-choice">
                        <input type="checkbox" value="${esc(col.name)}" ${selected.has(col.name) ? 'checked' : ''} ${col.key ? 'disabled' : ''}>
                        <span>${esc(col.name)}</span><small>${esc(col.type)}${col.key ? ' · Matching key' : ''}</small>
                    </label>`).join('') || '<p>No matching columns.</p>';
                $('column-count').textContent = `${selected.size} of ${plural(options.length, 'column')} selected`;
            }
            search.addEventListener('input', renderChoices);
            list.addEventListener('change', ({target}) => {
                if (target.checked) selected.add(target.value);
                else selected.delete(target.value);
                const focused = target.value;
                renderChoices();
                [...list.querySelectorAll('input')].find((input) => input.value === focused)?.focus();
            });
            all.addEventListener('change', () => {
                for (const col of shown()) {
                    if (col.key) continue;
                    if (all.checked) selected.add(col.name);
                    else selected.delete(col.name);
                }
                renderChoices();
            });
            const updateFilter = () => {
                $('scope-fields').hidden = !$('filter-rows').checked;
                const range = $('scope-mode').value === 'range';
                $('scope-equal').hidden = range;
                $('scope-range').hidden = !range;
            };
            $('filter-rows').addEventListener('change', updateFilter);
            $('scope-mode').addEventListener('change', updateFilter);
            renderChoices();
            updateFilter();
            submit.disabled = false;
        } catch (error) {
            if (ticket !== request || !panel.isConnected || !$('dialog').open) return;
            panel.textContent = '';
            dialogStatus(error.message, 'error');
        }
    }

    tablePicker.addEventListener('change', () => {
        if (!saveTable()) {
            tablePicker.value = String(active);
            searchableSelect(tablePicker);
            return;
        }
        active = Number(tablePicker.value);
        void showTable();
    });
    form.addEventListener('submit', (event) => {
        event.preventDefault();
        if (!options.length || !saveTable()) return;
        mapping = settings;
        resetPreview();
        renderMapping();
        closeDialog();
    });
    void showTable();
});

async function compare(clearNotice = true) {
    if (clearNotice) notice();
    resetPreview();
    const ticket = revision;
    previewLoading = true;
    renderMapping();
    renderPreview();
    const input = syncSetup();
    try {
        const { token } = await api('/sync/preview', 'POST', input);
        if (ticket !== revision) {
            void api(`/sync/jobs/${token}`, 'DELETE').catch(() => {});
            return;
        }
        compareJob = token;
        const result = await waitForJob(token, (message) => {
            if ($('compare-progress')) $('compare-progress').textContent = message;
        }, () => ticket === revision);
        if (result && ticket === revision) {
            preview = result;
            enabled = preview.tables.map((table) => new Set(defaultOperations(table).filter((op) => !table.blocked?.[op])));
            let first = preview.tables.findIndex((table) => differenceCount(table) > 0);
            if (first < 0) first = preview.tables.findIndex((table) => !table.error);
            currentTable = Math.max(0, first);
            await loadPreviewRows();
        }
    } catch (error) {
        if (ticket === revision) notice(error.message);
    } finally {
        if (ticket === revision) {
            compareJob = null;
            previewLoading = false;
            renderMapping();
            renderPreview();
        }
    }
}

$('compare').addEventListener('click', () => void compare());

function changeCount(counts) {
    return actions.reduce((sum, op) => sum + counts[op], 0);
}

function availableCount(table, operation) {
    return table.blocked?.[operation] ? 0 : table.counts[operation];
}

function differenceCount(table) {
    return changeCount(table.counts);
}

function tableVisible(table, selected) {
    return onlySelected ? changeCount(selected) > 0
        : Boolean(table.error) || showIdentical || differenceCount(table) > 0;
}

function rowFilterCount(table, selected) {
    if (onlySelected) return changeCount(selected);
    if (filter === 'all') return differenceCount(table) + table.counts.same;
    if (filter === 'differences') return differenceCount(table);
    return table.counts[filter];
}

function resetRowWindow() {
    clearTimeout(rowSearchTimeout);
    rowWindow?.controller.abort();
    rowWindow = null;
    previewRows = [];
    visiblePreviewRows = [];
}

async function fetchRowWindow(view, offset, count = false) {
    const result = await api(`/sync/jobs/${view.token}/row-window`, 'POST', {
        ...view.query, offset, limit: rowBatchSize, count,
    }, false, view.controller.signal);
    if (rowWindow !== view) return;
    if (count) view.total = result.total;
    view.batches.set(offset, result.rows);
    view.version++;
    if (view.batches.size > 6) view.batches.delete(view.batches.keys().next().value);
}

function rowWindowError(view, error) {
    if (rowWindow !== view || error.name === 'AbortError') return;
    if (error.status === 409) expiredPreview(error);
    else notice(error.message);
}

async function loadPreviewRows() {
    resetRowWindow();
    const totals = selectedCounts();
    if (!tableVisible(preview.tables[currentTable], totals[currentTable])) {
        const next = preview.tables.findIndex((table, index) => tableVisible(table, totals[index]));
        if (next >= 0) currentTable = next;
    }
    const table = preview.tables[currentTable];
    const search = rowSearch.trim();
    const total = rowFilterCount(table, totals[currentTable]);
    const visible = !table.error && tableVisible(table, totals[currentTable]);
    const view = {
        token: preview.token, controller: new AbortController(), total,
        batches: new Map(), pending: new Set(), failed: new Set(), version: 0, loading: visible && total > 0,
        query: {
            table: currentTable, filter, search, selected: onlySelected,
            operations: onlySelected ? [...enabled[currentTable]] : [],
            excluded: onlySelected ? [...excluded].filter(([, row]) => row.tableIndex === currentTable).map(([id]) => id) : [],
        },
    };
    rowWindow = view;
    renderPreview();
    if (!view.loading) return;

    try {
        await fetchRowWindow(view, 0, Boolean(search));
    } catch (error) {
        rowWindowError(view, error);
        view.total = 0;
    } finally {
        if (rowWindow === view) {
            view.loading = false;
            renderPreview();
        }
    }
}

function paintedColumns(table) {
    const indices = table.columns.map((_, index) => index);
    if (!changedColumnsOnly || !table.changed_columns?.length || ['insert', 'delete', 'same'].includes(filter) && !onlySelected) {
        return indices;
    }
    return indices.filter((index) => table.key.includes(index) || table.changed_columns.includes(index));
}

const gridBodyHeight = (total) => Math.min(total * rowHeight, 8_000_000);

function spacerRow(height, columns) {
    return height > 0 ? `<tr class="grid-spacer" aria-hidden="true"><td colspan="${columns}" style="height:${height}px"></td></tr>` : '';
}

function scheduleGridPaint() {
    if (gridFrame) return;
    gridFrame = requestAnimationFrame(() => {
        gridFrame = 0;
        paintGridRows();
    });
}

function paintGridRows() {
    const source = $('source-grid');
    const target = $('target-grid');
    const view = rowWindow;
    if (!source || !target || !source.clientHeight || !view?.total) return;

    const table = preview.tables[currentTable];
    const indices = paintedColumns(table);
    const bodyHeight = gridBodyHeight(view.total);
    const viewport = Math.max(1, source.clientHeight - source.querySelector('thead').offsetHeight);
    const scrollLimit = bodyHeight - viewport;
    const scale = scrollLimit > 0 ? (view.total * rowHeight - viewport) / scrollLimit : 1;
    const position = Math.min(view.total * rowHeight - 1, Math.max(0, source.scrollTop * scale));
    const first = Math.floor(position / rowHeight);
    const last = Math.min(view.total, first + Math.ceil(viewport / rowHeight) + 1);
    const start = Math.max(0, first - 8);
    const end = Math.min(view.total, last + 8);
    const top = Math.max(0, Math.round(source.scrollTop - (position - start * rowHeight)));
    const bottom = Math.max(0, bodyHeight - top - (end - start) * rowHeight);
    const paintKey = [start, end, top, first, last, view.version].join('/');
    if (view.paintKey === paintKey) {
        refreshPairedHover();
        return;
    }
    view.paintKey = paintKey;

    const rows = [];
    for (let index = start; index < end; index++) {
        const offset = Math.floor(index / rowBatchSize) * rowBatchSize;
        rows.push(view.batches.get(offset)?.[index - offset]);
        if (view.batches.has(offset) || view.pending.has(offset) || view.failed.has(offset)) continue;
        view.pending.add(offset);
        void fetchRowWindow(view, offset).catch((error) => {
            view.failed.add(offset);
            rowWindowError(view, error);
        }).finally(() => {
            view.pending.delete(offset);
            scheduleGridPaint();
        });
    }
    previewRows = rows.filter(Boolean);
    visiblePreviewRows = rows.slice(first - start, last - start).filter(Boolean);
    for (const [node, isSource] of [[source, true], [target, false]]) {
        const count = indices.length + (isSource ? 3 : 1);
        const scrollTop = node.scrollTop;
        node.querySelector('tbody').innerHTML = spacerRow(top, count) +
            rows.map((row) => row ? gridRow(isSource, table, row, indices) : spacerRow(rowHeight, count)).join('') +
            spacerRow(bottom, count);
        node.scrollTop = scrollTop;
    }
    const eligible = visiblePreviewRows.filter((row) => enabled[currentTable].has(row.op));
    const selected = eligible.filter((row) => rowSelected(row)).length;
    const check = $('select-visible-rows');
    check.disabled = !eligible.length;
    check.checked = selected > 0 && selected === eligible.length;
    check.indeterminate = selected > 0 && selected < eligible.length;
    $('visible-row-count').textContent = `${format.format(first + 1)}–${format.format(last)} of ${plural(view.total, 'row')}`;
    refreshPairedHover();
}

function selectedCounts() {
    const totals = preview.tables.map((table, index) => Object.fromEntries(
        actions.map((op) => [op, enabled[index].has(op) ? table.counts[op] : 0]),
    ));
    for (const { tableIndex, operation } of excluded.values()) {
        if (enabled[tableIndex].has(operation)) totals[tableIndex][operation]--;
    }
    return totals;
}

function clearExcluded(tableIndex, operations) {
    for (const [id, item] of excluded) {
        if (item.tableIndex === tableIndex && operations.has(item.operation)) excluded.delete(id);
    }
}

function rowSelected(row, tableIndex = currentTable) {
    return enabled[tableIndex].has(row.op) && !excluded.has(row.id);
}

function tableSummary(totals) {
    let visibleCount = 0;
    const rows = preview.tables.map((table, index) => {
        const selected = totals[index];
        if (!tableVisible(table, selected)) return '';
        visibleCount++;
        if (table.error) return `<tr data-table-index="${index}" class="${index === currentTable ? 'current-table' : ''}">
            <td></td><td><button class="table-name" data-show-table="${index}" aria-pressed="${index === currentTable}">${icon('table')}${esc(table.source)}</button></td>
            <td class="target-name">${esc(table.target)}</td><td colspan="4" class="compare-error">${esc(table.error)}</td>
        </tr>`;
        const choices = actions.map((op) => {
            const total = table.counts[op];
            const chosen = selected[op];
            const blocked = table.blocked?.[op];
            const title = blocked || `${chosen} of ${total} ${op} operations selected`;
            return `<td><label class="summary-choice" title="${esc(title)}">
                <input type="checkbox" data-table-op="${index}:${op}" aria-label="Include ${op} for ${esc(table.target)}"
                    ${availableCount(table, op) ? '' : 'disabled'} ${total && enabled[index].has(op) ? 'checked' : ''} data-partial="${enabled[index].has(op) && chosen < total}">
                <span class="${op} count-chip">${chosen && chosen !== total ? `${format.format(chosen)}/` : ''}${format.format(total)}</span>
            </label></td>`;
        }).join('');
        return `<tr data-table-index="${index}" class="${index === currentTable ? 'current-table' : ''}">
            <td><input type="checkbox" data-pick-table="${index}" aria-label="Include table ${esc(table.target)}"
                ${actions.some((op) => availableCount(table, op)) ? '' : 'disabled'} ${actions.some((op) => selected[op] > 0) ? 'checked' : ''}></td>
            <td><button class="table-name" data-show-table="${index}" aria-pressed="${index === currentTable}">${icon('table')}${esc(table.source)}</button></td>
            <td class="target-name">${esc(table.target)}</td>${choices}<td class="identical-count">${format.format(table.counts.same)}</td>
        </tr>`;
    }).join('');
    const operationHeaders = actions.map((op) => {
        const available = preview.tables.reduce((sum, table) => sum + availableCount(table, op), 0);
        const selected = totals.reduce((sum, table) => sum + table[op], 0);
        return `<th><label class="check-label" title="Select ${op} changes across all tables">
            <input type="checkbox" data-all-op="${op}" aria-label="Include all ${op}s"
                ${available ? '' : 'disabled'} ${available && selected === available ? 'checked' : ''}
                data-partial="${selected > 0 && selected < available}">
            ${labels[op]}
        </label></th>`;
    }).join('');
    const failed = preview.tables.filter((table) => table.error).length;
    return `<div class="table-toolbar overview-toolbar">
        <div><strong>Table comparison</strong><small>${visibleCount === preview.tables.length
            ? plural(visibleCount, 'table') : `${format.format(visibleCount)} of ${plural(preview.tables.length, 'table')}`}${failed ? ` · ${plural(failed, 'table')} failed` : ''}</small></div>
        <div class="overview-options">
            <label class="check-label"><input type="checkbox" id="identical-tables" ${showIdentical ? 'checked' : ''} ${onlySelected ? 'disabled' : ''}>Show identical tables</label>
            <label class="check-label"><input type="checkbox" id="only-selected" ${onlySelected ? 'checked' : ''}>Selected changes only</label>
        </div>
    </div>
    <div class="overview-scroll"><table class="overview-table">
        <thead><tr><th aria-label="Include table"></th><th>Source table</th><th>Destination table</th>${operationHeaders}<th>Unchanged</th></tr></thead>
        <tbody>${rows || `<tr><td colspan="7">${onlySelected ? 'No selected changes.' : 'All compared tables match.'}</td></tr>`}</tbody>
    </table></div>`;
}

function renderPreview() {
    $('preview-status').hidden = !preview;
    $('apply-bar').hidden = !preview || currentView !== 'sync';
    if (!preview) {
        $('results').innerHTML = `<div class="empty" role="status"><span>${icon('compare')}</span>
            <strong>${previewLoading ? 'Comparing records…' : 'Waiting for comparison'}</strong>
            <p id="compare-progress">${previewLoading ? 'Reading source and destination tables.' : 'Choose your databases and tables, then compare to see the differences.'}</p>
            ${previewLoading ? '<button type="button" class="button secondary compact" id="cancel-comparison">Cancel comparison</button>' : ''}</div>`;
        return;
    }

    const tableScroll = document.querySelector('.overview-scroll')?.scrollTop ?? 0;
    const leftScroll = $('source-grid')?.scrollLeft ?? 0;
    const rightScroll = $('target-grid')?.scrollLeft ?? 0;
    const gridTop = $('source-grid')?.scrollTop ?? 0;
    const searchBox = document.activeElement?.id === 'row-search' ? document.activeElement : null;
    const date = new Date(preview.compared_at);
    $('preview-status').innerHTML = `${icon('check')} Compared at ${esc(date.toLocaleTimeString('en', { hour: '2-digit', minute: '2-digit' }))}`;
    const table = preview.tables[currentTable];
    const totals = selectedCounts();
    const visibleTable = tableVisible(table, totals[currentTable]);
    const view = rowWindow;
    const indices = table.error ? [] : paintedColumns(table);
    const samples = view?.batches.get(0) ?? [];
    const defaultWidths = indices.map((index) => {
        const length = samples.reduce((max, row) => Math.max(max,
            row.before?.[index]?.length ?? 0, row.after?.[index]?.length ?? 0), table.columns[index].length);
        const min = table.key.includes(index) ? 53 : 66;
        return Math.min(160, Math.max(min, 16 + length * 5.8));
    });
    const savedWidths = columnWidths.get(columnWidthKey(table));
    const widths = indices.map((index, i) => savedWidths?.get(table.columns[index]) ?? defaultWidths[i]);
    const filters = { differences: 'All changes', insert: 'Inserts', update: 'Updates', delete: 'Deletes', same: 'Unchanged', all: 'All rows' };
    const skipped = [
        ['Source columns skipped', table.skipped_source], ['Destination columns skipped', table.skipped_target],
        ['Unselected columns', table.omitted], ['Audit columns copied on INSERT only', table.audit_columns],
    ]
        .filter(([, names]) => names?.length)
        .map(([label, names]) => `<span><strong>${label}</strong> ${esc(names.join(', '))}</span>`);
    const blocked = Object.entries(table.blocked ?? {}).map(([op, reason]) =>
        `<span class="operation-blocked"><strong>${labels[op]} unavailable</strong> ${esc(reason)}</span>`);
    const notes = [...skipped, ...blocked];
    if (preview.time_zones) {
        notes.push('<span class="preview-time-zone"><strong>MySQL TIMESTAMP values</strong> Compared and synced in UTC</span>');
    }
    if (table.filter) {
        const scope = table.filter;
        const predicates = scope.mode === 'equals'
            ? [`${scope.column} = ${scope.value || '(empty string)'}`]
            : [scope.from && `${scope.column} ≥ ${scope.from}`, scope.before && `${scope.column} < ${scope.before}`].filter(Boolean);
        notes.push(`<span><strong>Row filter</strong> ${esc(predicates.join(' and '))}</span>`);
    }
    const failedDetail = table.error ? `<div class="empty"><strong>Comparison failed for ${esc(table.source)} → ${esc(table.target)}</strong><p>${esc(table.error)}</p></div>` : '';
    $('results').innerHTML = tableSummary(totals) + (visibleTable && table.error ? failedDetail : visibleTable ? `
        <div class="table-toolbar detail-toolbar">
            <div><strong>Row comparison</strong><small>${esc(table.source)} → ${esc(table.target)}${table.key.length ? '' : ' · Exact row match'}</small></div>
            <div class="filters">
                <input type="search" id="row-search" aria-label="Search Source and Destination rows" placeholder="Search rows…" value="${esc(rowSearch)}" autocomplete="off">
                ${onlySelected ? '' : `<span class="select"><select id="row-filter" aria-label="Filter rows">${Object.entries(filters).map(([key, label]) => option(key, label)).join('')}</select></span>`}
                <label class="check-label"><input type="checkbox" id="changed-columns-only" ${changedColumnsOnly ? 'checked' : ''}>Changed columns only</label>
                <label class="check-label"><input type="checkbox" id="link-preview-scroll" ${linkedScroll ? 'checked' : ''}>Link horizontal scroll</label>
            </div>
        </div>
        ${notes.length ? `<div class="comparison-notes">${notes.join('')}</div>` : ''}
        ${view?.loading ? '<div class="empty" role="status"><strong>Loading rows…</strong></div>' : view?.total ? `
            <div class="comparison-grids">
                ${grid('source', table, indices, widths, view.total)}${grid('target', table, indices, widths, view.total)}
            </div>
            <div class="preview-row-status" id="visible-row-count"></div>`
        : `<div class="empty"><span>${icon('check')}</span><strong>${rowSearch.trim() || filter !== 'differences' ? 'No matching rows' : 'No differences'}</strong></div>`}
    ` : '');

    document.querySelector('.overview-scroll').scrollTop = tableScroll;
    document.querySelectorAll('[data-partial="true"]').forEach((input) => { input.indeterminate = true; });
    if ($('row-filter')) {
        $('row-filter').value = filter;
        searchableSelect($('row-filter'));
    }
    if (searchBox && $('row-search')) {
        $('row-search').focus({ preventScroll: true });
        $('row-search').setSelectionRange(searchBox.selectionStart, searchBox.selectionEnd);
    }
    restoreGridScroll($('source-grid'), leftScroll);
    restoreGridScroll($('target-grid'), rightScroll);
    if ($('source-grid')) {
        $('source-grid').scrollTop = gridTop;
        $('target-grid').scrollTop = gridTop;
        view.paintKey = '';
        view.widths = widths;
        view.defaultWidths = defaultWidths;
        paintGridRows();
    }
    renderApply(totals);
}

function columnWidthKey(table) {
    return JSON.stringify([endpoints.source.id, endpoints.source.database, table.source, endpoints.target.id, endpoints.target.database, table.target]);
}

function gridWidth(widths, source) {
    return widths.reduce((sum, width) => sum + width, source ? 104 : 1);
}

function grid(side, table, indices, widths, total) {
    const source = side === 'source';
    const variables = indices.map((index, i) => `--grid-column-${index}:${widths[i]}px`).join(';');
    return `<div class="comparison-pane ${side}">
        <div class="pane-heading">${icon('database')} <strong>${source ? 'Source' : 'Destination'}</strong><span>${esc(endpoints[side].database)}</span></div>
        <div class="grid-scroll" id="${side}-grid" tabindex="0" aria-label="${source ? 'Source' : 'Destination'} rows"><table class="grid-table"
            style="--grid-width:${gridWidth(widths, source)}px;${variables}">
            <colgroup>${source ? '<col class="grid-checkbox"><col class="grid-operation">' : ''}
                ${indices.map((index) => `<col style="width:var(--grid-column-${index})">`).join('')}<col></colgroup>
            <thead><tr>
                ${source ? '<th class="grid-checkbox"><input type="checkbox" id="select-visible-rows" aria-label="Select visible eligible rows"></th><th class="grid-operation">Action</th>' : ''}
                ${indices.map((index, i) => `<th class="grid-field ${table.key.includes(index) ? 'key-field' : ''}" style="--field-width:var(--grid-column-${index})" title="${esc(table.columns[index])}">
                    ${esc(table.columns[index])}<span class="column-resize" data-resize-column="${index}" tabindex="0"
                        role="separator" aria-orientation="vertical" aria-label="Resize ${esc(table.columns[index])}"
                        aria-valuemin="${minColumnWidth}" aria-valuemax="${maxColumnWidth}" aria-valuenow="${widths[i]}"
                        title="Drag or use arrow keys to resize. Double-click to reset."></span>
                </th>`).join('')}<th aria-hidden="true"></th>
            </tr></thead>
            <tbody>${spacerRow(gridBodyHeight(total), indices.length + (source ? 3 : 1))}</tbody>
        </table></div>
    </div>`;
}

function gridRow(source, table, row, indices) {
    const key = table.key.map((index) => (row.after ?? row.before)[index]).join(' / ') || `row ${format.format(row.id)}`;
    const values = source ? row.after : row.before ?? (row.op === 'same' ? row.after : null);
    const changed = source ? row.op === 'insert' : row.op === 'delete';
    return `<tr data-paired-row="${row.id}">
        ${source ? `<td class="grid-checkbox">${row.op === 'same' ? '' : `<input type="checkbox" data-row="${row.id}" aria-label="Include ${row.op} for ${esc(key)}" ${rowSelected(row) ? 'checked' : ''} ${enabled[currentTable].has(row.op) ? '' : 'disabled'}>`}</td>
        <td class="grid-operation"><button class="badge ${row.op} row-action" data-detail="${row.id}" title="View row ${esc(key)}">${icon(opIcon[row.op])}${labels[row.op]}</button></td>` : ''}
        ${indices.map((index) => {
            const keyField = table.key.includes(index);
            const highlight = (changed || row.fields?.includes(index)) && values;
            const display = values ? values[index] ?? 'NULL' : '—';
            return `<td class="grid-field ${keyField ? 'key-field' : ''} ${highlight ? (source ? 'cell-new' : 'cell-old') : ''}
                ${!values || values[index] == null ? 'cell-null' : ''}" style="--field-width:var(--grid-column-${index})" title="${esc(display)}">${esc(display)}</td>`;
        }).join('')}<td aria-hidden="true"></td>
    </tr>`;
}

function setRowSelection(row, selected) {
    if (selected) excluded.delete(row.id);
    else excluded.set(row.id, { tableIndex: currentTable, operation: row.op });
}

function selectTable(index) {
    currentTable = index;
    void loadPreviewRows();
}
function showRow(id) {
    const table = preview.tables[currentTable];
    const row = previewRows.find((item) => item.id === id);
    if (!row) return;
    const key = table.key.map((index) => (row.after ?? row.before)[index]).join(' / ') || `row ${format.format(row.id)}`;
    const display = (values, index) => values ? esc(values[index] ?? 'NULL') : '—';
    const lines = table.columns.map((column, index) => {
        const changed = row.fields?.includes(index) || row.op === 'insert' || row.op === 'delete';
        return `<tr><td class="key">${esc(column)}</td>
            <td><span class="val ${changed && row.after ? 'after' : ''}">${display(row.after, index)}</span></td>
            <td><span class="val ${changed && row.before ? 'before' : ''}">${display(row.before ?? (row.op === 'same' ? row.after : null), index)}</span></td></tr>`;
    }).join('');
    showDialog(`${labels[row.op]} · ${key}`, `${table.source} → ${table.target}`, `
        <div class="mapping-dialog"><table class="detail-table"><thead><tr><th>Column</th><th>Source</th><th>Destination</th></tr></thead><tbody>${lines}</tbody></table></div>
        <div class="dialog-actions" style="margin-top:12px"><button class="button secondary" data-cancel>Done</button></div>`, true);
}

function setOperation(index, operation, checked) {
    if (checked) {
        enabled[index].add(operation);
        clearExcluded(index, new Set([operation]));
    } else enabled[index].delete(operation);
}

function restoreGridScroll(grid, position) {
    if (!grid || grid.scrollLeft === position) return;
    grid.scrollLeft = position;
    mirroredScroll.set(grid, grid.scrollLeft);
}

function setPairedHover(node) {
    const id = node?.closest('[data-paired-row]')?.dataset.pairedRow;
    if (id === highlightedRows[0]?.dataset.pairedRow && highlightedRows.every((row) => row.isConnected)) return;
    for (const row of highlightedRows) row.classList.remove('paired-hover');
    highlightedRows = id === undefined ? [] : [...$('results').querySelectorAll(`[data-paired-row="${id}"]`)];
    for (const row of highlightedRows) row.classList.add('paired-hover');
}

function refreshPairedHover() {
    setPairedHover(rowPointer ? document.elementFromPoint(rowPointer.x, rowPointer.y) : null);
}

function resizeColumn(column, requested) {
    const table = preview?.tables[currentTable];
    const grids = [$('source-grid'), $('target-grid')];
    if (!table || !grids.every(Boolean)) return;
    const index = paintedColumns(table).indexOf(column);
    if (index === -1) return;
    const key = columnWidthKey(table);
    const overrides = columnWidths.get(key) ?? new Map();
    const name = table.columns[column];
    const width = requested == null
        ? rowWindow.defaultWidths[index]
        : Math.round(Math.min(maxColumnWidth, Math.max(minColumnWidth, requested)));
    if (requested == null) overrides.delete(name);
    else overrides.set(name, width);
    if (overrides.size) columnWidths.set(key, overrides);
    else columnWidths.delete(key);
    rowWindow.widths[index] = width;
    for (const [index, grid] of grids.entries()) {
        const element = grid.querySelector('table');
        element.style.setProperty(`--grid-column-${column}`, `${width}px`);
        element.style.setProperty('--grid-width', `${gridWidth(rowWindow.widths, index === 0)}px`);
        grid.querySelector(`[data-resize-column="${column}"]`).setAttribute('aria-valuenow', width);
    }
}

$('results').addEventListener('pointerdown', (event) => {
    const handle = event.target.closest('[data-resize-column]');
    if (!handle || event.button !== 0) return;
    event.preventDefault();
    handle.focus({ preventScroll: true });
    handle.setPointerCapture(event.pointerId);
    const column = Number(handle.dataset.resizeColumn);
    resizingColumn = {
        handle, column, pointer: event.pointerId, x: event.clientX, view: rowWindow,
        width: Number(handle.getAttribute('aria-valuenow')),
    };
    $('results').classList.add('resizing-columns');
    rowPointer = null;
    setPairedHover(null);
});

$('results').addEventListener('pointermove', (event) => {
    if (resizingColumn?.pointer === event.pointerId && resizingColumn.view === rowWindow && event.buttons & 1) {
        resizeColumn(resizingColumn.column, resizingColumn.width + event.clientX - resizingColumn.x);
        return;
    }
    if (event.pointerType === 'touch') return;
    rowPointer = { x: event.clientX, y: event.clientY };
    setPairedHover(event.target);
});

function finishColumnResize(event) {
    if (resizingColumn?.pointer !== event.pointerId) return;
    if (event.type === 'lostpointercapture' && event.target !== resizingColumn.handle) return;
    const distance = event.clientX - resizingColumn.x;
    if (event.type === 'pointerup' && resizingColumn.view === rowWindow && distance) {
        resizeColumn(resizingColumn.column, resizingColumn.width + distance);
    }
    resizingColumn = null;
    $('results').classList.remove('resizing-columns');
}

for (const event of ['pointerup', 'pointercancel', 'lostpointercapture']) {
    $('results').addEventListener(event, finishColumnResize);
}

$('results').addEventListener('pointerleave', () => {
    rowPointer = null;
    setPairedHover(null);
});

$('results').addEventListener('dblclick', (event) => {
    const handle = event.target.closest('[data-resize-column]');
    if (handle) resizeColumn(Number(handle.dataset.resizeColumn), null);
});

$('results').addEventListener('keydown', (event) => {
    const handle = event.target.closest('[data-resize-column]');
    if (!handle || !['ArrowLeft', 'ArrowRight', 'Home'].includes(event.key)) return;
    event.preventDefault();
    const current = Number(handle.getAttribute('aria-valuenow'));
    const width = event.key === 'Home' ? null : current + (event.key === 'ArrowLeft' ? -12 : 12);
    resizeColumn(Number(handle.dataset.resizeColumn), width);
});

function mirrorGridScroll(from, to) {
    if (!from || !to) return;
    const range = from.scrollWidth - from.clientWidth;
    if (range > 0) restoreGridScroll(to, from.scrollLeft / range * (to.scrollWidth - to.clientWidth));
}

$('results').addEventListener('scroll', (event) => {
    const from = event.target;
    if (from.id !== 'source-grid' && from.id !== 'target-grid') return;
    const to = $(from.id === 'source-grid' ? 'target-grid' : 'source-grid');
    const vertical = mirroredTop.get(from);
    mirroredTop.delete(from);
    if (to && vertical !== from.scrollTop && to.scrollTop !== from.scrollTop) {
        to.scrollTop = from.scrollTop;
        mirroredTop.set(to, to.scrollTop);
    }
    scheduleGridPaint();
    const mirrored = mirroredScroll.get(from);
    mirroredScroll.delete(from);
    if (linkedScroll && from.scrollLeft !== mirrored) {
        mirrorGridScroll(from, to);
    }
}, true);

window.addEventListener('resize', scheduleGridPaint);
$('results').addEventListener('input', (event) => {
    if (event.target.id !== 'row-search' || event.isComposing) return;
    rowSearch = event.target.value;
    clearTimeout(rowSearchTimeout);
    rowSearchTimeout = setTimeout(loadPreviewRows, 240);
});

$('results').addEventListener('change', (event) => {
    const { target } = event;
    if (target.id === 'changed-columns-only') {
        changedColumnsOnly = target.checked;
        renderPreview();
        return;
    }
    if (target.id === 'select-visible-rows') {
        for (const row of visiblePreviewRows) {
            if (enabled[currentTable].has(row.op)) setRowSelection(row, target.checked);
        }
        if (onlySelected) void loadPreviewRows();
        else renderPreview();
        return;
    }
    if (target.id === 'link-preview-scroll') {
        linkedScroll = target.checked;
        if (linkedScroll) {
            const source = $('source-grid');
            const destination = $('target-grid');
            if (source?.scrollLeft || !destination?.scrollLeft) mirrorGridScroll(source, destination);
            else mirrorGridScroll(destination, source);
        }
        return;
    }
    if (target.id === 'only-selected') {
        onlySelected = target.checked;
        void loadPreviewRows();
        return;
    }
    if (target.id === 'identical-tables') {
        showIdentical = target.checked;
        if (!tableVisible(preview.tables[currentTable], selectedCounts()[currentTable])) {
            void loadPreviewRows();
            return;
        }
    } else if (target.id === 'row-filter') {
        filter = target.value;
        void loadPreviewRows();
        return;
    } else if (target.dataset.allOp) {
        const op = target.dataset.allOp;
        preview.tables.forEach((table, index) => {
            if (availableCount(table, op)) setOperation(index, op, target.checked);
        });
    } else if (target.dataset.tableOp) {
        const [index, op] = target.dataset.tableOp.split(':');
        setOperation(Number(index), op, target.checked);
    } else if (target.dataset.pickTable !== undefined) {
        const i = Number(target.dataset.pickTable);
        const table = preview.tables[i];
        enabled[i] = new Set();
        if (target.checked) {
            enabled[i] = new Set(['insert', 'update'].filter((op) => !table.blocked?.[op]));
            if (!availableCount(table, 'insert') && !availableCount(table, 'update') && availableCount(table, 'delete')) enabled[i].add('delete');
            clearExcluded(i, enabled[i]);
        }
    } else if (target.dataset.row) {
        const row = previewRows.find((item) => item.id === Number(target.dataset.row));
        if (row) setRowSelection(row, target.checked);
    } else return;
    if (onlySelected) void loadPreviewRows();
    else renderPreview();
});

$('results').addEventListener('click', (event) => {
    if (event.target.closest('input, label, select')) return;
    const button = event.target.closest('button');
    if (button?.id === 'cancel-comparison') {
        resetPreview();
        renderMapping();
        return;
    }
    const summaryRow = event.target.closest('[data-table-index]');
    if (summaryRow) {
        selectTable(Number(summaryRow.dataset.tableIndex));
        return;
    }
    if (button?.dataset.detail) {
        showRow(Number(button.dataset.detail));
        return;
    }
});

function renderApply(tables) {
    const counts = Object.fromEntries(actions.map((op) => [op, tables.reduce((sum, table) => sum + table[op], 0)]));
    const total = actions.reduce((sum, op) => sum + counts[op], 0);
    $('selection-count').textContent = `${plural(total, 'change')} selected`;
    $('selection-detail').textContent = actions.filter((op) => counts[op]).map((op) => plural(counts[op], op)).join(' · ') || 'Select changes to continue';
    $('open-apply').disabled = !total;
}

function expiredPreview(error) {
    setDialogBusy(false);
    closeDialog();
    resetPreview();
    renderMapping();
    notice(error.message);
    window.scrollTo({ top: 0, behavior: 'smooth' });
}

$('open-apply').addEventListener('click', async () => {
    const destination = connections.find((item) => String(item.id) === endpoints.target.id);
    const description = `${destination?.name ?? 'Destination'} / ${endpoints.target.database}`;
    showDialog('SQL preview', description, '<div id="dialog-status" class="dialog-status" role="status">Generating SQL for the selected changes…</div>', true);
    $('dialog').classList.add('sql-dialog');
    setDialogBusy(true);
    try {
        const { token } = await api('/sync/script', 'POST', { token: preview.token, operations: enabled.map((ops) => [...ops]), excluded: [...excluded.keys()] });
        const result = await waitForJob(token, (message) => dialogStatus(message));
        void showScript(description, result);
    } catch (error) {
        if (error.status === 409) expiredPreview(error);
        else showDialog('SQL preview', description, `<div class="dialog-status error" role="alert">${esc(error.message)}</div>`, true);
    } finally {
        setDialogBusy(false);
    }
});

$('dialog').addEventListener('close', () => $('dialog').classList.remove('sql-dialog'));

async function showScript(description, review) {
    const { script } = review;
    const omitted = new Map();
    const range = 75;
    let scriptPage = 0;
    let pageRequest = 0;
    showDialog('SQL preview', description, `
        <form id="apply-form">
            <div class="script-toolbar"><div id="script-totals" class="summary-line"></div>
                <button type="button" class="button secondary compact" id="copy-script">Copy selected SQL</button></div>
            <div class="script-scroll"><table class="script-table" aria-label="SQL statements"><tbody id="script-lines"></tbody></table></div>
            <div class="script-pagination"><span id="script-range"></span>
                <div class="pager"><button class="icon-button" type="button" id="script-prev" aria-label="Previous statements">${icon('chevron-left')}</button>
                    <button class="icon-button" type="button" id="script-next" aria-label="Next statements">${icon('chevron-right')}</button></div></div>
            <label class="check-label confirm-delete" id="script-delete-warning" hidden><input id="confirm-delete" type="checkbox"><span id="script-delete-label"></span></label>
            <div class="dialog-status" id="dialog-status" role="status" hidden></div>
            <div class="dialog-actions">${cancelButton}<button class="button primary" id="submit-sync" disabled>Run sync</button></div>
        </form>`, true);
    const line = (text, number, statement) => `<tr>
        <td class="script-check">${statement ? `<input type="checkbox" aria-label="Include statement ${number}" data-statement="${statement.id}" data-operation="${statement.operation}" ${omitted.has(statement.id) ? '' : 'checked'}>` : ''}</td>
        <td class="line-number">${number}</td>
        <td><code class="${statement?.operation ?? 'transaction'}">${esc(text)}</code></td>
    </tr>`;

    function renderScriptSelection() {
        const counts = { ...script.counts };
        for (const operation of omitted.values()) counts[operation]--;
        $('script-totals').innerHTML = actions.filter((op) => counts[op]).map((op) => `<span class="badge ${op}">${icon(opIcon[op])}${esc(plural(counts[op], op))}</span>`).join('') || '<span>No statements selected</span>';
        $('script-delete-warning').hidden = !counts.delete;
        $('script-delete-label').textContent = `I confirm deleting ${plural(counts.delete, 'row')} from the destination.`;
        $('submit-sync').classList.toggle('danger', !!counts.delete);
        $('submit-sync').classList.toggle('primary', !counts.delete);
        $('submit-sync').disabled = script.total === omitted.size || Boolean(counts.delete && !$('confirm-delete').checked);
    }

    async function renderScriptPage() {
        const request = ++pageRequest;
        const body = $('script-lines');
        $('script-prev').disabled = true;
        $('script-next').disabled = true;
        body.innerHTML = '<tr><td colspan="3">Loading statements…</td></tr>';
        const start = scriptPage * range;
        try {
            const lines = await api(`/sync/jobs/${review.token}/script?offset=${start}`);
            if (request !== pageRequest || !body.isConnected || !$('dialog').open) return;
            body.innerHTML = (scriptPage ? '' : script.begin.map((text, i) => line(text, i + 1)).join('')) +
                lines.map((statement, i) => line(statement.sql, script.begin.length + start + i + 1, statement)).join('') +
                (start + lines.length === script.total ? line(script.end, script.begin.length + script.total + 1) : '');
            $('script-range').textContent = `${format.format(start + 1)}–${format.format(start + lines.length)} of ${plural(script.total, 'statement')}`;
            $('script-prev').disabled = !scriptPage;
            $('script-next').disabled = start + range >= script.total;
            document.querySelector('.script-scroll').scrollTop = 0;
            renderScriptSelection();
        } catch (error) {
            if (request === pageRequest && body.isConnected && $('dialog').open) {
                body.innerHTML = '';
                if (error.status === 409) expiredPreview(error);
                else dialogStatus(error.message, 'error');
            }
        }
    }

    $('script-prev').addEventListener('click', () => { scriptPage--; renderScriptPage(); });
    $('script-next').addEventListener('click', () => { scriptPage++; renderScriptPage(); });
    $('confirm-delete').addEventListener('change', renderScriptSelection);
    $('script-lines').addEventListener('change', (event) => {
        const id = Number(event.target.dataset.statement);
        if (event.target.checked) omitted.delete(id);
        else omitted.set(id, event.target.dataset.operation);
        $('confirm-delete').checked = false;
        renderScriptSelection();
    });
    $('copy-script').addEventListener('click', async () => {
        try {
            const sql = await api(`/sync/jobs/${review.token}/export`, 'POST', { excluded: [...omitted.keys()] }, true);
            await navigator.clipboard.writeText(sql);
            dialogStatus('Selected SQL copied.', 'success');
        } catch {
            dialogStatus('Clipboard access is unavailable. You can select and copy the SQL text directly.', 'error');
        }
    });

    const form = $('apply-form');
    form.addEventListener('submit', async (event) => {
        event.preventDefault();
        if (dialogBusy || $('submit-sync').disabled) return;
        setDialogBusy(true);
        const controls = [...form.querySelectorAll('input, button')];
        controls.forEach((control) => { control.disabled = true; });
        dialogStatus('Applying selected statements in a destination transaction…');
        try {
            const { token } = await api('/sync/apply', 'POST', { script_token: review.token, excluded: [...omitted.keys()], confirm_delete: $('confirm-delete').checked });
            const result = await waitForJob(token, (message) => dialogStatus(message));
            setDialogBusy(false);
            closeDialog();
            const warning = result.history_warning ? ' · Could not save the history entry' : '';
            notice(`Sync complete · ${actions.map((op) => plural(result.counts[op], op)).join(' · ')}${warning}`, true);
            await compare(false);
        } catch (error) {
            if (error.status === 409) expiredPreview(error);
            else dialogStatus(error.message, 'error');
        } finally {
            setDialogBusy(false);
            controls.forEach((control) => { control.disabled = false; });
            if ($('script-lines') && $('dialog').open) renderScriptPage();
        }
    });
    await renderScriptPage();
}
$('open-transfer').addEventListener('click', () => {
    const setup = syncSetup();
    setup.tables = setup.tables.map(({ source, target }) => ({ source, target }));
    const describe = (endpoint) => {
        const profile = connections.find((item) => item.id === endpoint.id);
        return `${profile?.name ?? ''} / ${endpoint.database}`;
    };
    showDialog('Replace destination data', 'All rows in the listed destination tables will be replaced by the corresponding source rows.', `
        <form id="transfer-form">
            <p><strong>Source</strong> ${esc(describe(setup.source))}</p>
            <p><strong>Destination</strong> ${esc(describe(setup.target))}</p>
            <div class="mapping-dialog"><table>
                <thead><tr><th>Source table</th><th>Destination table</th></tr></thead>
                <tbody>${setup.tables.map((table) => `<tr><td>${esc(table.source)}</td><td>${esc(table.target)}</td></tr>`).join('')}</tbody>
            </table></div>
            <label class="check-label confirm-delete"><input type="checkbox" id="confirm-transfer">Replace every row in these destination tables</label>
            <div class="dialog-status" id="dialog-status" role="status" hidden></div>
            <div class="dialog-actions">${cancelButton}<button class="button danger" id="submit-transfer" disabled>Run transfer</button></div>
        </form>`);

    const confirm = $('confirm-transfer');
    const submit = $('submit-transfer');
    confirm.addEventListener('change', () => { submit.disabled = !confirm.checked; });
    $('transfer-form').addEventListener('submit', async (event) => {
        event.preventDefault();
        if (dialogBusy || !confirm.checked) return;
        setDialogBusy(true);
        const controls = [...event.currentTarget.querySelectorAll('button, input')];
        controls.forEach((control) => { control.disabled = true; });
        dialogStatus('Starting transfer…');
        try {
            const { token } = await api('/transfer', 'POST', { setup, confirm: true });
            const result = await waitForJob(token, (message) => dialogStatus(message));
            setDialogBusy(false);
            closeDialog();
            resetPreview();
            renderMapping();
            const warning = result.history_warning ? ' · Could not save the history entry' : '';
            notice(`Transfer complete · ${plural(result.counts.insert, 'row')} copied · ${plural(result.counts.delete, 'previous row')} removed${warning}`, true);
        } catch (error) {
            dialogStatus(error.message, 'error');
        } finally {
            setDialogBusy(false);
            controls.forEach((control) => { control.disabled = false; });
            submit.disabled = !confirm.checked;
        }
    });
});

const navigation = [...document.querySelectorAll('.navigation [data-view]')];

function showView(link) {
    const view = link.dataset.view;
    currentView = view;
    const transfer = view === 'transfer';
    const title = link.textContent.trim();
    $('sync-view').hidden = view === 'connections';
    $('connections-view').hidden = view !== 'connections';
    $('data-heading').textContent = title;
    $('data-description').textContent = transfer
        ? 'Replace the rows in selected destination tables with the current source data.'
        : 'Compare databases and choose which changes to apply to your destination.';
    for (const id of ['open-presets', 'configure-columns', 'compare', 'sync-preview']) $(id).hidden = transfer;
    $('open-transfer').hidden = !transfer;
    $('apply-bar').hidden = !preview || view !== 'sync';
    for (const item of navigation) {
        const active = item === link;
        item.classList.toggle('active', active);
        if (active) item.setAttribute('aria-current', 'page');
        else item.removeAttribute('aria-current');
    }
    document.title = `Relay · ${title}`;
    $('breadcrumb-current').textContent = title;
    renderMapping();
    if (view === 'sync' && preview) scheduleGridPaint();
}

function showCurrentLocation() {
    const path = window.location.pathname.replace(/\/$/, '');
    const link = navigation.find((item) => item.pathname === path);
    if (link) showView(link);
}

for (const link of navigation) {
    link.addEventListener('click', (event) => {
        if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
        event.preventDefault();
        if (window.location.pathname === link.pathname) return;
        history.pushState(null, '', link.href);
        showCurrentLocation();
    });
}

window.addEventListener('popstate', showCurrentLocation);

async function reloadConnections(changedId) {
    connections = await api('/connections');
    renderConnections();
    if (sides.some((side) => endpoints[side].id === String(changedId))) {
        presetOperations.clear();
        const exists = connections.some((item) => item.id === changedId);
        await Promise.all(sides.map((side) => {
            const current = endpoints[side];
            if (current.id !== String(changedId)) return undefined;
            return chooseConnection(side, exists ? current.id : '', current.database);
        }));
        await loadMapping();
    }
}

function connectionForm(connection) {
    if (connection?.is_demo) {
        showDialog(connection.name, 'SQLite demo connection', `<p class="dialog-status">${esc(connection.path)}</p>
            <div class="dialog-actions" style="margin-top:12px"><button class="button danger-outline push" id="remove-connection">Remove</button><button class="button secondary" data-cancel>Done</button></div>`);
        $('remove-connection').addEventListener('click', () => removeConnection(connection));
        return;
    }
    showDialog(connection ? 'Edit connection' : 'New connection', 'Save a database connection to use as source or destination.', `
        <form id="connection-form">
            <label>Connection name <input name="name" maxlength="80" required value="${esc(connection?.name)}" placeholder="e.g. Staging"></label>
            <label>Database engine <span class="select"><select name="driver" id="driver"><option value="mysql">MySQL / MariaDB</option><option value="sqlite">SQLite</option></select></span></label>
            <div class="form-fields" id="mysql-fields">
                <div class="field-row">
                    <label>Host <input name="host" id="host" value="${esc(connection?.host ?? '127.0.0.1')}"></label>
                    <label>Port <input name="port" id="port" type="number" min="1" max="65535" value="${connection?.port ?? 3306}"></label>
                </div>
                <div class="field-row">
                    <label>Username <input name="username" id="username" autocomplete="off" value="${esc(connection?.username)}"></label>
                    <label>Password <input name="password" type="password" autocomplete="new-password" placeholder="${connection?.driver === 'mysql' ? 'Keep saved password' : 'Database password'}"></label>
                </div>
                <label class="check-label"><input name="tls" type="checkbox" ${connection?.tls ? 'checked' : ''}>Use verified TLS</label>
                ${connection?.driver === 'mysql' ? '<label class="check-label"><input name="keep_password" type="checkbox" checked>Keep saved password when blank</label>' : ''}
            </div>
            <div class="form-fields" id="sqlite-fields" hidden><label>Absolute file path <input id="path" name="path" value="${esc(connection?.path)}" placeholder="/path/to/database.sqlite"></label></div>
            <div class="dialog-status" id="dialog-status" role="status" hidden></div>
            <div class="dialog-actions">
                ${connection ? '<button type="button" class="button danger-outline push" id="remove-connection">Remove</button>' : ''}
                <button type="button" class="button secondary" id="test-connection">Test connection</button>
                <button class="button primary" id="save-connection">Save connection</button>
            </div>
        </form>`);
    const form = $('connection-form');
    $('driver').value = connection?.driver ?? 'mysql';
    searchableSelect($('driver'));
    const toggle = () => {
        const sqlite = $('driver').value === 'sqlite';
        $('mysql-fields').hidden = sqlite;
        $('sqlite-fields').hidden = !sqlite;
        for (const field of ['host', 'port', 'username']) $(field).required = !sqlite;
        $('path').required = sqlite;
    };
    $('driver').addEventListener('change', toggle);
    toggle();

    const submit = async (test) => {
        if (dialogBusy || !form.reportValidity()) return;
        const data = Object.fromEntries(new FormData(form));
        const payload = { name: data.name, driver: data.driver };
        if (data.driver === 'mysql') {
            Object.assign(payload, {
                host: data.host.trim(), port: Number(data.port), username: data.username,
                password: data.password, tls: data.tls === 'on', keep_password: data.keep_password === 'on',
            });
        } else {
            payload.path = data.path.trim();
        }
        if (connection) payload.id = connection.id;
        const buttons = [...form.querySelectorAll('button')];
        setDialogBusy(true);
        buttons.forEach((button) => { button.disabled = true; });
        dialogStatus('Connecting…');
        try {
            if (test) {
                const databaseList = await api('/connections/test', 'POST', payload);
                dialogStatus(`Connection successful. ${plural(databaseList.length, 'database')} available.`, 'success');
                return;
            }
            const saved = await api(connection ? '/connections/' + connection.id : '/connections', connection ? 'PUT' : 'POST', payload);
            setDialogBusy(false);
            closeDialog();
            notice('Connection saved.', true);
            await reloadConnections(saved.id);
        } catch (error) {
            if ($('dialog').open) dialogStatus(error.message, 'error');
            else notice(error.message);
        } finally {
            setDialogBusy(false);
            buttons.forEach((button) => { button.disabled = false; });
        }
    };
    $('test-connection').addEventListener('click', () => void submit(true));
    form.addEventListener('submit', (event) => {
        event.preventDefault();
        void submit(false);
    });
    $('remove-connection')?.addEventListener('click', () => removeConnection(connection));
}

function removeConnection(connection) {
    showDialog('Remove connection', `Remove the saved profile for ${connection.name} from Relay.`, `
        <div class="dialog-status" id="dialog-status" role="status" hidden></div>
        <div class="dialog-actions">${cancelButton}<button class="button danger" id="confirm-remove">Remove profile</button></div>`);
    const confirm = $('confirm-remove');
    confirm.addEventListener('click', async () => {
        setDialogBusy(true);
        confirm.disabled = true;
        try {
            await api('/connections/' + connection.id, 'DELETE');
            setDialogBusy(false);
            closeDialog();
            notice('Connection profile removed.', true);
            await reloadConnections(connection.id);
        } catch (error) {
            if ($('dialog').open) dialogStatus(error.message, 'error');
            else notice(error.message);
        } finally {
            setDialogBusy(false);
            confirm.disabled = false;
        }
    });
}

for (const id of ['new-connection', 'quick-add']) $(id).addEventListener('click', () => connectionForm());
for (const id of ['saved-list', 'connection-cards']) {
    $(id).addEventListener('click', (event) => {
        const button = event.target.closest('[data-connection]');
        if (!button) return;
        const connection = connections.find((item) => item.id === Number(button.dataset.connection));
        if (!connection) return;
        if (button.dataset.connectionAction === 'remove') removeConnection(connection);
        else connectionForm(connection);
    });
}
$('guide').addEventListener('click', () => showDialog('Data sync guide', 'Changes flow from source to destination.', `
    <ol class="guide-list">
        <li>Choose a connection and database on each side. On MySQL or MariaDB, the same connection can be used for two databases.</li>
        <li>Map tables, then choose Compare &amp; preview. Relay uses columns with matching names and types. Without a shared key, it matches rows by the values in those columns.</li>
        <li>Review proposed inserts, updates, and deletes. Open a row to inspect the full values.</li>
        <li>Choose the tables, operations, and rows to apply. Open Preview SQL to inspect or uncheck individual statements, then click Run sync. Delete statements require confirmation.</li>
    </ol>`));

const mappingKey = (table) => JSON.stringify([table.source, table.target]);
const defaultOperations = (table) => presetOperations.get(mappingKey(table)) ?? ['insert', 'update'];

function syncSetup() {
    const setup = { tables: mapping };
    for (const side of sides) {
        setup[side] = { id: Number(endpoints[side].id), database: endpoints[side].database };
    }
    return setup;
}

async function loadPreset(configuration) {
    const { setup, operations } = configuration;
    if (!sides.every((side) => connections.some((item) => item.id === setup[side].id))) {
        throw new Error('A saved connection used in this preset has been removed.');
    }

    presetOperations.clear();
    const pending = sides.map((side) => chooseConnection(side, String(setup[side].id), setup[side].database));
    await loadMapping();
    await Promise.all(pending);
    for (const side of sides) {
        if (endpoints[side].database !== setup[side].database) {
            endpoints[side].database = '';
            renderEndpoint(side);
        }
    }
    if (!sides.every((side) => endpoints[side].database)) {
        await loadMapping();
        throw new Error('A database saved in this preset is unavailable. Select a database before comparing.');
    }

    await loadMapping(setup.tables);
    presetOperations = new Map(setup.tables.map((table, index) => [mappingKey(table), operations[index]]));
    const missing = setup.tables.length - mapping.length;
    return missing ? `${plural(missing, 'mapping')} unavailable. Review the table mapping before comparing.` : '';
}

$('open-presets').addEventListener('click', () => {
    showDialog('Sync presets', 'Save or load a source, destination, table mapping, and operation selection.', `
        <div id="preset-list" class="saved-presets">Loading presets…</div>
        <div class="dialog-status" id="dialog-status" role="status" hidden></div>
        ${mapping.length && !mappingLoading ? `
            <form id="save-preset" class="preset-form">
                <label>Preset name <input name="name" maxlength="80" required></label>
                <button class="button primary">Save current setup</button>
            </form>` : '<p class="dialog-status">Configure a table mapping to save a preset.</p>'}
    `);
    const list = $('preset-list');
    const form = $('save-preset');
    let presets = [];

    async function refresh() {
        const records = await api('/sync/presets');
        if (!list.isConnected || !$('dialog').open) return;
        presets = records ?? [];
        list.innerHTML = presets.map((preset) => {
            const { source, target, tables } = preset.configuration.setup;
            const available = [source, target].every((endpoint) => connections.some((item) => item.id === endpoint.id));
            return `<article>
                <div><strong>${esc(preset.name)}</strong><small>${esc(source.database)} → ${esc(target.database)} · ${plural(tables.length, 'mapping')}${available ? '' : ' · Connection removed'}</small></div>
                <div class="dialog-actions"><button class="button secondary compact" data-load-preset="${preset.id}" ${available ? '' : 'disabled'}>Load</button>
                    <button class="button danger-outline compact" data-remove-preset="${preset.id}" aria-label="Remove ${esc(preset.name)}">Remove</button></div>
            </article>`;
        }).join('') || '<p class="dialog-status">No saved presets.</p>';
    }

    async function change(work) {
        if (!list.isConnected || !$('dialog').open || dialogBusy) return;
        const controls = [...$('dialog-body').querySelectorAll('button, input')].filter((control) => !control.disabled);
        setDialogBusy(true);
        controls.forEach((control) => { control.disabled = true; });
        dialogStatus('');
        try {
            await work();
        } catch (error) {
            dialogStatus(error.message, 'error');
        } finally {
            controls.forEach((control) => { control.disabled = false; });
            setDialogBusy(false);
        }
    }

    form?.addEventListener('submit', (event) => {
        event.preventDefault();
        const name = new FormData(form).get('name').trim();
        if (!name) {
            dialogStatus('Enter a preset name.', 'error');
            return;
        }
        void change(async () => {
            const operations = mapping.map((table, index) => [...(enabled[index] ?? defaultOperations(table))]);
            await api('/sync/presets', 'POST', { name, configuration: { setup: syncSetup(), operations } });
            await refresh();
            form.reset();
            dialogStatus('Preset saved.', 'success');
        });
    });

    list.addEventListener('click', (event) => {
        const button = event.target.closest('button');
        if (!button) return;
        const loading = button.dataset.loadPreset;
        const preset = presets.find((item) => item.id === Number(loading ?? button.dataset.removePreset));
        if (!preset) return;
        if (!loading && !window.confirm(`Remove preset ${preset.name}?`)) return;
        void change(async () => {
            if (loading) {
                const warning = await loadPreset(preset.configuration);
                setDialogBusy(false);
                closeDialog();
                notice(warning || `Preset loaded · ${preset.name}`, !warning);
            } else {
                await api('/sync/presets/' + preset.id, 'DELETE');
                await refresh();
                dialogStatus('Preset removed.', 'success');
            }
        });
    });
    void refresh().catch((error) => {
        if (list.isConnected && $('dialog').open) {
            list.textContent = '';
            dialogStatus(error.message, 'error');
        }
    });
});

$('open-history').addEventListener('click', () => {
    const range = 25;
    const statusLabels = {
        running: 'Running', succeeded: 'Completed', failed: 'Failed', interrupted: 'Outcome unknown',
        preview_changed: 'Preview changed', confirmation_required: 'Delete confirmation needed',
        connection_unavailable: 'Connection unavailable',
    };
    showDialog('Run history', 'Sync and transfer runs saved on this device.', `
        <div class="mapping-dialog history-table"><table>
            <thead><tr><th>Started</th><th>Type</th><th>Source</th><th>Destination</th><th>Changes applied</th><th>Status</th></tr></thead>
            <tbody id="history-rows"></tbody>
        </table></div>
        <div class="dialog-status" id="dialog-status" role="status" hidden></div>
        <div class="dialog-actions">
            <button class="button secondary" id="history-prev" disabled>Previous</button>
            <button class="button secondary" id="history-next" disabled>Next</button>
            <button class="button secondary" id="history-refresh">Refresh</button>
        </div>
    `, true);
    const rows = $('history-rows');
    const previous = $('history-prev');
    const next = $('history-next');
    const refresh = $('history-refresh');
    let offset = 0;

    async function show() {
        previous.disabled = next.disabled = refresh.disabled = true;
        dialogStatus('');
        rows.innerHTML = '<tr><td colspan="6">Loading history…</td></tr>';
        try {
            const history = await api(`/sync/history?offset=${offset}`);
            if (!rows.isConnected || !$('dialog').open) return;
            rows.innerHTML = (history.runs ?? []).map((run) => `<tr>
                <td>${esc(new Date(run.started_at).toLocaleString('en'))}</td>
                <td>${run.kind === 'transfer' ? 'Transfer' : 'Sync'}</td>
                <td><strong>${esc(run.source_name)}</strong><small>${esc(run.source_database)}</small></td>
                <td><strong>${esc(run.target_name)}</strong><small>${esc(run.target_database)}</small></td>
                <td>${run.status === 'succeeded' ? actions.map((op) => plural(run.counts[op], op)).join(' · ') : '—'}</td>
                <td>${esc(statusLabels[run.status] ?? run.status)}</td>
            </tr>`).join('') || '<tr><td colspan="6">No runs yet.</td></tr>';
            next.disabled = !history.more;
        } catch (error) {
            if (rows.isConnected && $('dialog').open) {
                rows.textContent = '';
                dialogStatus(error.message, 'error');
            }
        } finally {
            previous.disabled = offset === 0;
            refresh.disabled = false;
        }
    }
    previous.addEventListener('click', () => { offset -= range; void show(); });
    next.addEventListener('click', () => { offset += range; void show(); });
    refresh.addEventListener('click', () => { offset = 0; void show(); });
    void show();
});

async function initialize() {
    try {
        connections = await api('/connections');
        renderConnections();
        const demo = connections.filter((item) => item.is_demo);
        if (demo.length >= 2 && connections.length === 2) {
            await Promise.all(sides.map((side, index) => chooseConnection(side, String(demo[index].id))));
            await loadMapping(['customers', 'orders', 'products'].map((table) => ({ source: table, target: table })));
            if (mapping.length && currentView === 'sync') await compare(false);
        }
    } catch (error) {
        notice(error.message);
    }
}

showCurrentLocation();
void initialize();
