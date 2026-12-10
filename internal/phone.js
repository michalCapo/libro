(function () {
  // Phone page: a list of the desktop's threads, then one panel at a time on the whole screen.
  // It never changes what the desktop window shows; it only attaches to running terminals.
  if (window.libroPhone) return;
  const root = el;
  const sid = props.sid;
  const style = document.createElement('style');
  style.textContent = props.css;
  document.head.appendChild(style);

  const statusText = {working: 'agents working', done: 'all agents done'};
  // The card icon as the desktop sidebar shows it: the agent status, otherwise the kind of thread.
  const cardIcon = {working: 'sync', done: 'check_circle_outline', worktree: 'account_tree'};
  const kindIcon = {agent: 'smart_toy', tool: 'build', terminal: 'terminal', browser: 'public', other: 'web_asset'};
  // Keys a phone keyboard lacks, on two rows after the picture key: Esc, Tab and the
  // answers 1–3 above, Ctrl+C (^C), the arrows and a wide Enter below. A key with an
  // icon shows it; its name stays for screen readers.
  const keys = [['Esc', '\x1b', 'Esc'], ['Tab', '\t', '', 'keyboard_tab'], ['Shift+Tab', '\x1b[Z', '', 'keyboard_tab'], ['1', '1', '1'], ['2', '2', '2'], ['3', '3', '3'],
    ['Ctrl+C', '\x03', '^C'], ['Left', '\x1b[D', '', 'arrow_back'], ['Up', '\x1b[A', '', 'arrow_upward'], ['Down', '\x1b[B', '', 'arrow_downward'], ['Right', '\x1b[C', '', 'arrow_forward'], ['Enter', '\r', '', 'keyboard_return']];
  let threads = props.threads || [];
  let projects = props.projects || [];
  let open = null; // {thread, panel, el}
  let shown = JSON.stringify(threads);
  let fontSize = 12;
  try { fontSize = Math.min(20, Math.max(8, Number(localStorage.getItem('libro.phone.fontSize')) || 12)); } catch (_) {}

  // The general workspace has an empty ID, so its address needs a sign of its own.
  const threadHash = id => '#' + (id ? encodeURIComponent(id) : '~');
  const hashThread = () => location.hash === '#~' ? '' : location.hash.length > 1 ? decodeURIComponent(location.hash.slice(1)) : null;
  const node = (tag, className, text) => {
    const item = document.createElement(tag);
    if (className) item.className = className;
    if (text !== undefined) item.textContent = text;
    return item;
  };
  const icon = name => node('span', 'material-icons-round', name);
  const button = (className, label, content) => {
    const item = node('button', className);
    item.type = 'button';
    item.setAttribute('aria-label', label);
    if (typeof content === 'string') item.textContent = content; else if (content) item.append(content);
    return item;
  };

  const bar = node('header', 'ph-bar');
  const back = button('ph-icon', 'Threads', icon('arrow_back'));
  const heading = node('div', 'ph-heading');
  const title = node('h1', '', 'Libro');
  const subtitle = node('p');
  heading.append(title, subtitle);
  const more = button('ph-icon', 'Thread menu', icon('more_vert'));
  more.setAttribute('aria-haspopup', 'true');
  more.setAttribute('aria-expanded', 'false');
  bar.append(back, heading, more);
  // The thread's panels, the text size and what the desktop's thread menu does sit in a menu, so the terminal keeps the screen.
  const menuLayer = node('div', 'ph-menu-layer');
  menuLayer.hidden = true;
  const menu = node('div', 'ph-menu');
  menu.setAttribute('role', 'menu');
  menu.setAttribute('aria-label', 'Thread menu');
  const tabs = node('div', 'ph-menu-panels');
  const sizeRow = node('div', 'ph-menu-size');
  const smaller = button('ph-icon', 'Smaller text', icon('text_decrease'));
  const sizeValue = node('span', 'ph-menu-size-value');
  const larger = button('ph-icon', 'Larger text', icon('text_increase'));
  sizeRow.append(node('span', '', 'Text size'), smaller, sizeValue, larger);
  const actions = node('div', 'ph-menu-actions');
  menu.append(tabs, sizeRow, actions);
  menuLayer.append(menu);
  const list = node('main', 'ph-list');
  const screen = node('main', 'ph-screen');
  const note = node('div', 'ph-note');
  const keyRow = node('div', 'ph-keys');
  keys.forEach(([label, data, text, glyph]) => {
    const key = button('ph-key', label, glyph ? icon(glyph) : text);
    key.dataset.key = data;
    if (label === 'Shift+Tab') key.classList.add('ph-back-tab');
    if (label === 'Enter') key.classList.add('ph-enter');
    keyRow.append(key);
  });
  // A phone cannot paste a picture into a terminal: this key sends pictures from the phone
  // and pastes their paths, which agents such as Claude Code attach as images.
  const attach = button('ph-key ph-attach', 'Attach image', icon('add_photo_alternate'));
  const picture = node('input');
  picture.type = 'file';
  picture.accept = 'image/*';
  picture.multiple = true;
  picture.hidden = true;
  keyRow.prepend(attach);
  const toast = node('div', 'ph-toast');
  toast.setAttribute('role', 'status');
  root.append(bar, list, screen, note, keyRow, toast, picture, menuLayer);

  // New thread: the desktop's project picker, on the whole screen.
  const picker = node('div', 'ph-picker');
  picker.setAttribute('role', 'dialog');
  picker.setAttribute('aria-label', 'New thread');
  picker.hidden = true;
  const searchBar = node('div', 'ph-search');
  const search = node('input');
  search.type = 'search';
  search.placeholder = 'Which project?';
  search.setAttribute('aria-label', 'Which project?');
  search.autocomplete = 'off';
  const dismiss = button('ph-icon', 'Close', icon('close'));
  searchBar.append(icon('search'), search, dismiss);
  const choice = node('div', 'ph-choice');
  choice.setAttribute('role', 'radiogroup');
  choice.setAttribute('aria-label', 'Where the thread works');
  const [worktree] = ['Own worktree', 'Project folder'].map((label, index) => {
    const input = node('input');
    input.type = 'radio';
    input.name = 'ph-place';
    input.checked = !index;
    const item = node('label');
    item.append(input, node('span', '', label));
    choice.append(item);
    return input;
  });
  const options = node('div', 'ph-options');
  const pickerStatus = node('p', 'ph-picker-status');
  pickerStatus.setAttribute('role', 'status');
  picker.append(searchBar, choice, pickerStatus, options);
  root.append(picker);

  // Merge and discard show what they change and ask first, in a sheet over the panel.
  const sheet = node('dialog', 'ph-sheet');
  sheet.setAttribute('aria-labelledby', 'ph-sheet-title');
  const sheetTitle = node('h2');
  sheetTitle.id = 'ph-sheet-title';
  const sheetSource = node('p', 'ph-sheet-source');
  const baseLabel = node('label', '', 'Destination branch');
  const base = node('select');
  baseLabel.append(base);
  const summary = node('pre', 'ph-sheet-summary');
  summary.setAttribute('aria-label', 'Changes');
  const sheetNote = node('p', 'ph-sheet-note');
  const sheetStatus = node('p', 'ph-sheet-status');
  sheetStatus.setAttribute('role', 'status');
  const sheetButtons = node('div', 'ph-sheet-actions');
  const cancel = node('button', '', 'Cancel');
  const confirm = node('button', 'ph-sheet-confirm');
  cancel.type = confirm.type = 'button';
  sheetButtons.append(cancel, confirm);
  sheet.append(sheetTitle, sheetSource, baseLabel, summary, sheetNote, sheetStatus, sheetButtons);
  root.append(sheet);

  function threadStatus(thread) {
    // As on the desktop: done only when no agent works.
    const states = thread.panels.filter(panel => panel.kind === 'agent').map(panelStatus);
    return states.includes('working') ? 'working' : states.includes('done') ? 'done' : '';
  }
  function panelStatus(panel) {
    const live = window.__libroAgentStatuses && window.__libroAgentStatuses[panel.id];
    return live !== undefined && open && open.panel.id === panel.id ? live : panel.status || '';
  }

  function newButton() {
    const add = button('ph-new', 'New thread', icon('add'));
    add.append(node('span', '', 'New thread'));
    add.onclick = openPicker;
    return add;
  }

  function renderList() {
    list.replaceChildren();
    if (!threads.length) {
      const empty = node('div', 'ph-empty');
      empty.append(node('h2', '', 'No open threads'), node('p', '', 'Threads with an agent or tool open in the desktop app show here.'), newButton());
      list.append(empty);
      return;
    }
    // Cards as in the desktop sidebar: a tall number, the description, then the project and branch and the status icon.
    threads.forEach((thread, index) => {
      const status = threadStatus(thread);
      const card = button('ph-card', threadTitle(thread) + (status ? ': ' + statusText[status] : ''));
      if (status) card.dataset.status = status;
      if (thread.kind) card.dataset.kind = thread.kind;
      const meta = node('small', 'ph-card-meta');
      if (thread.project) meta.append(node('span', 'ph-card-project', thread.project));
      if (thread.branch) meta.append(node('span', 'ph-card-branch', thread.branch));
      // Numbered as the desktop numbers its cards, up to nine.
      card.append(node('span', 'ph-card-number', index < 9 ? String(index + 1) : ''), node('strong', '', thread.title || ''), meta, icon(cardIcon[status] || cardIcon[thread.kind] || 'chat_bubble_outline'));
      card.onclick = () => show(thread.id, '', true);
      list.append(card);
    });
    list.append(newButton());
  }

  // As the desktop's picker: General, then recent projects with the desktop's current one first, then the rest.
  // A Git project gets its own worktree or works in its folder; other projects work in their folder.
  function renderPicker() {
    options.replaceChildren();
    const row = (label, glyph, hint, run) => {
      const item = button('ph-option', label, icon(glyph));
      item.dataset.label = label.toLowerCase();
      const text = node('small');
      text.append(...[hint].flat());
      item.append(node('span', '', label), text);
      item.onclick = () => { if (!picker.dataset.busy) run(); };
      options.append(item);
    };
    const heading = text => options.append(node('h3', '', text));
    const project = p => {
      const git = p.git && p.branch;
      const hint = git ? [worktree.checked ? 'New worktree from ' : 'Opens folder on ', node('code', '', p.branch)] : p.git ? 'Opens folder · No branch' : 'Opens folder · No Git';
      row(p.label || p.name, 'folder_open', hint, () => create(p.name, !(worktree.checked && git)));
    };
    row('General', 'chat_bubble_outline', 'Chat without a folder', () => create('', false));
    const recent = projects.filter(p => p.recent), rest = projects.filter(p => !p.recent);
    if (recent.length) { heading('Recent'); recent.forEach(project); }
    if (rest.length) { heading('All projects'); rest.forEach(project); }
    filterPicker();
  }
  function filterPicker() {
    const query = search.value.trim().toLowerCase();
    [...options.children].forEach(item => { item.hidden = item.dataset.label ? !item.dataset.label.includes(query) : !!query; });
  }
  // push adds a history entry, so the back gesture closes the picker.
  function openPicker(push = true) {
    search.value = '';
    pickerStatus.textContent = '';
    delete picker.dataset.busy;
    renderPicker();
    picker.hidden = false;
    if (push) history.pushState({picker: true}, '', location.href);
  }
  function closePicker() {
    picker.hidden = true;
    search.blur();
  }
  function create(project, folder) {
    if (!window.__ws || !__ws.call('phone.thread.create', {sid, project, folder})) {
      pickerStatus.textContent = 'Libro is not connected. Try again in a moment.';
      return;
    }
    picker.dataset.busy = 'true';
    pickerStatus.textContent = 'Creating the thread…';
  }
  // The new thread opens in place of the picker, so the back gesture returns to the list.
  // A picker closed while waiting leaves the phone where it is.
  function created(nextThreads, nextProjects, id) {
    const waiting = !picker.hidden && picker.dataset.busy;
    update(nextThreads, nextProjects);
    if (!waiting) return;
    closePicker();
    if (!threads.some(item => item.id === id)) return;
    history.replaceState({thread: id}, '', threadHash(id));
    show(id, '', false);
  }
  function failed(message) {
    delete picker.dataset.busy;
    pickerStatus.textContent = message;
  }
  search.addEventListener('input', filterPicker);
  choice.addEventListener('change', renderPicker);
  dismiss.onclick = () => history.back();

  // A card without a description goes by its branch, as on the desktop.
  function threadTitle(thread) {
    return thread.title || thread.branch || thread.project || 'Thread';
  }
  function threadPlace(thread) {
    return [thread.project, thread.branch].filter(Boolean).join(' / ');
  }

  function renderTabs() {
    tabs.replaceChildren();
    if (!open) return;
    open.thread.panels.forEach(panel => {
      const tab = button('ph-tab', panel.name, icon(kindIcon[panel.kind] || 'public'));
      tab.setAttribute('role', 'menuitemradio');
      tab.append(node('span', '', panel.name));
      const status = panelStatus(panel);
      if (status) tab.dataset.status = status;
      const current = panel.id === open.panel.id;
      tab.setAttribute('aria-checked', String(current));
      if (current) tab.append(icon('check'));
      tab.onclick = () => { closeMenu(); show(open.thread.id, panel.id, false); };
      tabs.append(tab);
    });
    tabs.hidden = open.thread.panels.length < 2;
  }
  const actionItems = {close: ['Close thread', 'close'], merge: ['Merge thread…', 'merge'], discard: ['Discard thread…', 'delete_outline']};
  function renderActions() {
    actions.replaceChildren();
    const names = open && open.thread.actions || [];
    names.forEach(name => {
      const [label, glyph] = actionItems[name];
      const item = button('ph-tab', label, icon(glyph));
      item.setAttribute('role', 'menuitem');
      item.append(node('span', '', label));
      if (name === 'discard') item.classList.add('ph-danger');
      const thread = open.thread;
      item.onclick = () => {
        closeMenu();
        // Close keeps everything, so it runs at once, as on the desktop.
        if (name === 'close') { if (!send('phone.thread.close', {sid, name: thread.id})) flash('Libro is not connected. Try again in a moment.'); } else openSheet(thread, name);
      };
      actions.append(item);
    });
    actions.hidden = !names.length;
  }
  function openMenu() {
    renderTabs();
    renderActions();
    sizeValue.textContent = String(fontSize);
    menuLayer.hidden = false;
    more.setAttribute('aria-expanded', 'true');
  }
  function closeMenu() {
    menuLayer.hidden = true;
    more.setAttribute('aria-expanded', 'false');
  }
  more.onclick = () => { if (menuLayer.hidden) openMenu(); else closeMenu(); };
  // A tap beside the menu closes it.
  menuLayer.onclick = event => { if (!menu.contains(event.target)) closeMenu(); };

  function closeTerminal() {
    if (!open || !open.el) return;
    window.__libroDisposeTerminal(open.el);
    open.el.remove();
    open.el = null;
  }

  // Opens a panel of a thread, its first agent when panelID is empty. push adds a history
  // entry, so the phone's back gesture returns to the list.
  function show(threadID, panelID, push) {
    const thread = threads.find(item => item.id === threadID);
    const panel = thread && (thread.panels.find(item => item.id === panelID) || thread.panels.find(item => item.kind === 'agent' && item.terminal) || thread.panels.find(item => item.terminal) || thread.panels[0]);
    if (!panel) { showList(); return; }
    if (push) history.pushState({thread: thread.id}, '', threadHash(thread.id));
    const same = open && open.panel.id === panel.id && open.panel.terminal === panel.terminal && open.el;
    if (!same) closeTerminal();
    // A Browser panel keeps its page while the list changes.
    const page = open && open.panel.id === panel.id ? open : null;
    if (open && !page) closeWeb();
    open = {thread, panel, el: same ? open.el : null, frame: page && page.frame, page: page ? page.page : '', request: page && page.request};
    // A reload, such as after a new Libro version, returns to this panel.
    try { sessionStorage.setItem('libro.phone.panel', JSON.stringify({thread: thread.id, panel: panel.id})); } catch (_) {}
    root.dataset.view = 'panel';
    title.textContent = threadTitle(thread);
    // Without tabs, the subtitle names the shown panel when the thread has more than one.
    // A Browser panel names the page the desktop shows.
    const shownName = panel.kind === 'browser' && panel.url ? panel.url.replace(/^https?:\/\//, '') : thread.panels.length > 1 ? panel.name : '';
    subtitle.textContent = [thread.title ? threadPlace(thread) : thread.branch ? thread.project || '' : '', shownName].filter(Boolean).join(' · ');
    renderTabs();
    if (panel.kind === 'browser') { showWeb(panel); return; }
    const terminal = !!panel.terminal;
    root.dataset.terminal = String(terminal);
    note.textContent = terminal ? '' : panel.kind === 'other' ? 'This panel opens in the Libro desktop app.' : 'This terminal is not running.';
    if (terminal && !open.el) {
      const host = node('div', 'ph-terminal');
      host.dataset.terminal = panel.terminal;
      host.dataset.terminalApp = panel.id;
      host.dataset.sid = sid;
      host.dataset.fontSize = String(fontSize);
      host.dataset.renderer = 'dom';
      screen.replaceChildren(host);
      open.el = host;
      window.__libroMountTerminal(host);
    }
  }

  // A Browser panel's local page shows through Libro under a host name of its own, one
  // label under this page's (see phone_web.go). The phone's page stays until the desktop
  // shows another address.
  function showWeb(panel) {
    const address = panel.url && panel.url !== 'about:blank' ? panel.url : '';
    if (!address || !panel.local) {
      closeWeb();
      open.page = '';
      webNote(address ? 'This page opens in the phone’s browser: ' : 'This panel shows no page.', address);
      return;
    }
    root.dataset.terminal = 'web';
    if (open.frame && open.page === address) return;
    open.page = address;
    open.request = String(++requests);
    if (!send('phone.web.open', {sid, panel: panel.id, request: open.request})) {
      // The next refresh tries again.
      open.page = '';
      open.retry = true;
      webNote('Libro is not connected. Try again in a moment.');
    }
  }
  function web(request, reply) {
    if (!open || open.request !== request) return;
    if (reply.error) { closeWeb(); open.page = ''; webNote(reply.error); return; }
    const host = location.hostname;
    const base = host === 'localhost' || host.endsWith('.localhost') ? host : 'localhost';
    if (!open.frame) {
      open.frame = node('iframe', 'ph-web');
      open.frame.title = open.panel.name;
      screen.replaceChildren(open.frame);
    }
    open.frame.src = location.protocol + '//' + reply.label + '.' + base + (location.port ? ':' + location.port : '') + reply.enter;
  }
  function webNote(text, link) {
    root.dataset.terminal = 'false';
    const message = node('p', '', text);
    if (link) {
      const anchor = node('a', '', link);
      anchor.href = link;
      anchor.target = '_blank';
      anchor.rel = 'noopener';
      message.append(anchor);
    }
    note.replaceChildren(message);
  }
  function closeWeb() {
    if (!open || !open.frame) return;
    open.frame.remove();
    open.frame = null;
  }

  // The thread's state on the sheet: {thread, action, info, agentMerge, request, busy, error, wasMerged}.
  let finish = null;
  let requests = 0;
  const send = (name, args) => !!window.__ws && __ws.call(name, args);
  function openSheet(thread, action) {
    finish = {thread, action, info: null, agentMerge: null, busy: false, error: ''};
    sheetSource.textContent = thread.branch || threadTitle(thread);
    base.replaceChildren();
    sheet.showModal();
    // A thread without a project has no Git work to show.
    if (thread.kind === 'thread') { finish.info = {}; renderSheet(); } else previewFinish('');
  }
  // Closing the sheet while the action runs leaves it running; its outcome then shows as a toast.
  function closeSheet() {
    finish = null;
    if (sheet.open) sheet.close();
  }
  function previewFinish(branch) {
    finish.info = null;
    finish.agentMerge = null;
    finish.request = String(++requests);
    renderSheet();
    if (!send('phone.thread.finish.preview', {sid, name: finish.thread.id, base: branch, request: finish.request})) {
      finish.error = 'Libro is not connected. Try again in a moment.';
      finish.request = '';
      renderSheet();
    }
  }
  function preview(request, reply) {
    if (!finish || finish.request !== request || finish.busy) return;
    if (reply.error) { finish.error = reply.error; finish.request = ''; renderSheet(); return; }
    finish.info = reply.info;
    finish.agentMerge = reply.agentMerge || null;
    // A refused removal must never turn the next tap into a discard of new work.
    if (reply.info.mergedBase) finish.wasMerged = true;
    base.replaceChildren(node('option', '', 'Choose a destination…'));
    base.firstChild.value = '';
    (reply.info.branches || []).forEach(branch => { const option = node('option', '', branch); option.value = branch; base.append(option); });
    base.value = reply.info.base;
    renderSheet();
  }
  // As the desktop's finish dialog: the changes, what the action does, and why it cannot run yet.
  function renderSheet() {
    const {thread, action, info, busy} = finish;
    const agent = thread.kind === 'thread', checkout = thread.kind === 'base', discard = action === 'discard';
    // An agent merged this thread, so removing it loses no commits and is not a discard.
    const merged = discard && !!(info && info.mergedBase);
    const fix = !discard && !!finish.agentMerge;
    sheetTitle.textContent = merged ? 'Remove merged thread' : discard ? 'Discard thread' : 'Merge thread';
    baseLabel.hidden = discard;
    summary.hidden = agent;
    summary.textContent = !info ? (finish.request ? 'Loading changes…' : '') : merged ? 'All commits are already in ' + info.mergedBase + '.' : discard ? info.dirty || (checkout ? 'No uncommitted changes.' : 'No uncommitted changes. Committed work will not be merged.') : info.summary || 'No commits to merge.';
    sheetNote.textContent = agent ? 'Stops its processes and removes it from the list for good. Its agent session can’t be reopened from Libro.'
      : merged ? 'Removes this thread, its branch, and its worktree folder, including ignored files. Stops its processes. Shared applications stay running.'
      : checkout ? 'Permanently deletes uncommitted changes and new files in this folder. Stops its processes and closes the thread. The branch, its commits and ignored files stay.'
      : discard ? 'Permanently deletes this thread, its branch, and its worktree folder, including uncommitted and ignored files. Stops its processes. Shared applications stay running.'
      : fix ? 'The thread’s agent merges the destination branch into this thread and resolves the conflicts. Then merge the thread again.'
      : 'After a successful merge, stops this thread’s processes and removes the thread, its branch, and its worktree folder, including ignored files. Shared applications stay running.';
    const blocker = !info ? '' : discard ? (finish.wasMerged && !merged ? 'This thread changed, so removing it could lose work. Cancel and open Discard thread again to review it.' : '') : info.blocker || '';
    sheetStatus.textContent = busy ? (checkout ? 'Discarding changes…' : discard ? 'Removing thread…' : 'Merging and removing thread…') : [finish.error, blocker].filter(Boolean).join(' ');
    confirm.textContent = agent ? 'Discard thread' : merged ? 'Remove thread' : discard ? (checkout ? 'Discard and close thread' : 'Discard and remove thread') : fix ? 'Ask agent to fix conflicts' : 'Merge and remove thread';
    confirm.classList.toggle('ph-danger', discard && !merged);
    confirm.disabled = busy || !info || !!blocker;
    cancel.textContent = busy ? 'Close' : 'Cancel';
    base.disabled = busy;
  }
  confirm.onclick = () => {
    if (!finish || confirm.disabled) return;
    const {thread, action, info} = finish;
    if (action === 'merge' && finish.agentMerge) { askAgent(finish.agentMerge); return; }
    finish.error = '';
    const sent = thread.kind === 'thread' ? send('phone.thread.discard', {sid, id: thread.id})
      : send('phone.thread.finish', {sid, name: thread.id, base: info.base, method: action === 'discard' ? (info.mergedBase ? 'cleanup' : 'discard') : 'merge', sourceHead: info.sourceHead, targetHead: info.targetHead});
    if (sent) finish.busy = true; else finish.error = 'Libro is not connected. Try again in a moment.';
    renderSheet();
  };
  // The conflict fix goes to the thread's agent, which the phone reaches only while it shows that terminal.
  function askAgent(request) {
    if (!request.appID || !open || open.panel.id !== request.appID || !window.__libroSendPageToolPrompt(request.prompt, true, request.appID)) {
      finish.error = request.appID ? 'Open the thread’s agent, then merge again.' : 'Start an agent in this thread, then merge again.';
      renderSheet();
      return;
    }
    closeSheet();
    flash('Merge request sent to the thread’s agent');
  }
  cancel.onclick = closeSheet;
  sheet.addEventListener('close', () => { finish = null; });
  // A tap on the dimmed page beside the sheet closes it.
  sheet.addEventListener('click', event => {
    const box = sheet.getBoundingClientRect();
    if (event.target === sheet && (event.clientY < box.top || event.clientY > box.bottom || event.clientX < box.left || event.clientX > box.right)) closeSheet();
  });
  // Another destination is a new preview; an error about the previous one does not apply.
  base.onchange = () => { finish.error = ''; previewFinish(base.value); };
  function finished(nextThreads, nextProjects, reply) {
    const pending = finish && finish.busy ? finish : null;
    // A busy sheet stays open while the list changes.
    update(nextThreads, nextProjects);
    if (pending && finish === pending) {
      pending.busy = false;
      if (reply.error) {
        pending.error = reply.error;
        if (reply.agentMerge) { pending.agentMerge = reply.agentMerge; renderSheet(); } else if (pending.thread.kind === 'thread') renderSheet(); else previewFinish(pending.info.base);
        return;
      }
      closeSheet();
    }
    flash(reply.error || reply.message || '');
  }

  function showList() {
    closeMenu();
    if (finish && !finish.busy) closeSheet();
    flash('');
    closeTerminal();
    open = null;
    root.dataset.view = 'list';
    title.textContent = 'Libro';
    subtitle.textContent = threads.length ? threads.length + (threads.length === 1 ? ' thread' : ' threads') : '';
    screen.replaceChildren();
    renderList();
  }

  function update(next, nextProjects) {
    if (Array.isArray(nextProjects) && JSON.stringify(nextProjects) !== JSON.stringify(projects)) {
      projects = nextProjects;
      // An open picker shows current branches and keeps its search.
      if (!picker.hidden && !picker.dataset.busy) renderPicker();
    }
    // Unchanged lists leave the screen alone, so scrolled tabs stay where they are.
    if (JSON.stringify(next) === shown) return;
    shown = JSON.stringify(next);
    threads = Array.isArray(next) ? next : [];
    if (!open) { showList(); return; }
    const thread = threads.find(item => item.id === open.thread.id);
    // A panel closed on the desktop leaves its thread, or the thread, on the phone too.
    if (!thread) { history.replaceState(null, '', location.pathname); showList(); return; }
    show(thread.id, thread.panels.some(panel => panel.id === open.panel.id) ? open.panel.id : '', false);
  }

  function refresh() {
    if (document.visibilityState !== 'visible' || !window.__ws) return;
    __ws.call('phone.list', {sid});
    if (open && open.retry) { open.retry = false; showWeb(open.panel); }
  }

  function sendKeys(data) {
    if (!open || !open.panel.terminal) return;
    window.__libroTerminalInput(open.panel.id, data);
  }

  // Buttons keep the focus where it is, so the phone keyboard stays open.
  keyRow.addEventListener('pointerdown', event => { if (event.target.closest('.ph-key')) event.preventDefault(); });
  keyRow.addEventListener('click', event => {
    const key = event.target.closest('.ph-key');
    if (key && key.dataset.key) sendKeys(key.dataset.key);
  });

  let toastTimer = 0;
  function flash(text, stay) {
    clearTimeout(toastTimer);
    toast.textContent = text;
    toast.style.bottom = keyRow.offsetHeight + 8 + 'px';
    if (text && !stay) toastTimer = setTimeout(() => { toast.textContent = ''; }, 4000);
  }
  // Phones give full-size JPEG or HEIC photos; the browser decodes them, and agents get a PNG
  // no larger than they read well. A picture the browser cannot decode is null.
  async function pngOf(file) {
    const url = URL.createObjectURL(file);
    try {
      const image = new Image();
      image.src = url;
      await image.decode();
      const scale = Math.min(1, 2000 / Math.max(image.naturalWidth, image.naturalHeight));
      const canvas = document.createElement('canvas');
      canvas.width = Math.max(1, Math.round(image.naturalWidth * scale));
      canvas.height = Math.max(1, Math.round(image.naturalHeight * scale));
      canvas.getContext('2d').drawImage(image, 0, 0, canvas.width, canvas.height);
      return await new Promise(done => canvas.toBlob(done, 'image/png'));
    } catch (_) {
      return null;
    } finally {
      URL.revokeObjectURL(url);
    }
  }
  // The pictures belong to the panel the picker opened on: a panel changed or closed
  // meanwhile gets nothing, and another panel never gets them.
  let target = null; // {id, terminal}
  const stillOpen = () => !!open && !!target && open.panel.id === target.id && open.panel.terminal === target.terminal;
  async function attachImages(files) {
    if (!files.length) return;
    if (!stillOpen()) { flash('Image not sent: the panel changed.'); return; }
    if (files.length > 8) { flash('Choose up to 8 images.'); return; }
    const panel = target.id;
    attach.disabled = true;
    flash(files.length === 1 ? 'Sending the image…' : 'Sending ' + files.length + ' images…', true);
    try {
      const pictures = (await Promise.all(files.map(pngOf))).filter(Boolean);
      if (!pictures.length) throw new Error(files.length === 1 ? 'the phone cannot read this picture' : 'the phone cannot read these pictures');
      const form = new FormData();
      pictures.forEach(png => form.append('images', png, 'image.png'));
      const response = await fetch('/attachments?' + new URLSearchParams({sid, id: panel}), {method: 'POST', body: form});
      if (!response.ok) throw new Error((await response.text()).trim());
      const paths = (await response.json()).paths || [];
      // The file picker hides the page, and a long stay reconnects the same terminal; wait for it.
      let sent = false;
      for (let tries = 0; !sent && tries < 40 && stillOpen(); tries++) {
        sent = window.__libroTerminalPastePaths(panel, paths);
        if (!sent) await new Promise(done => setTimeout(done, 250));
      }
      if (!sent) throw new Error(stillOpen() ? 'the terminal is not connected' : 'the panel changed');
      const skipped = files.length - pictures.length;
      flash(skipped ? skipped + (skipped === 1 ? ' picture' : ' pictures') + ' could not be read.' : '');
    } catch (err) {
      flash('Image not sent: ' + (err.message || 'try again') + '.');
    } finally {
      attach.disabled = false;
      picture.value = '';
      target = null;
    }
  }
  // A picture copied on the phone, such as a screenshot. The phone's page runs on
  // localhost, where the browser lets it read the clipboard after asking once.
  async function clipboardImages() {
    try {
      const images = [];
      for (const item of await navigator.clipboard.read()) {
        const type = item.types.find(name => name.startsWith('image/'));
        if (type) images.push(await item.getType(type));
      }
      return images;
    } catch (_) {
      return [];
    }
  }
  // The key sends a copied picture; without one it opens the picker.
  let pickNext = false;
  attach.onclick = async () => {
    if (!open || !open.panel.terminal || attach.disabled) return;
    target = {id: open.panel.id, terminal: open.panel.terminal};
    if (pickNext) { pickNext = false; flash(''); picture.click(); return; }
    attach.disabled = true; // a second tap while the clipboard is read sends nothing twice
    const copied = await clipboardImages();
    attach.disabled = false;
    if (copied.length) { attachImages(copied); return; }
    // The picker opens only shortly after a tap; a slow answer to the clipboard question ends
    // that time, so the next tap opens the picker at once.
    if (navigator.userActivation && !navigator.userActivation.isActive) {
      pickNext = true;
      flash('Tap the picture key again to choose a picture.');
      return;
    }
    picture.click();
  };
  // Paste in the terminal, from the keyboard's clipboard or a long press, sends a copied picture too.
  screen.addEventListener('paste', event => {
    const files = [...(event.clipboardData?.items || [])].filter(item => item.kind === 'file' && item.type.startsWith('image/')).map(item => item.getAsFile()).filter(Boolean);
    if (!files.length || !open || !open.panel.terminal || attach.disabled) return;
    event.preventDefault();
    event.stopPropagation();
    target = {id: open.panel.id, terminal: open.panel.terminal};
    attachImages(files);
  }, true);
  picture.addEventListener('change', () => attachImages([...picture.files]));

  // xterm scrolls neither by touch nor by wheel on a phone, so a drag or the wheel moves the terminal here.
  // A tap, which may move the finger a little, still reaches the terminal and opens the phone keyboard for typing into it.
  let touch = null; // {x, y, dragging}
  screen.addEventListener('touchstart', event => {
    touch = event.touches.length === 1 ? {x: event.touches[0].clientX, y: event.touches[0].clientY, dragging: false} : null;
  }, {passive: true});
  screen.addEventListener('touchmove', event => {
    if (!touch || !open || !open.el) return;
    const point = event.touches[0];
    if (!touch.dragging && Math.hypot(point.clientX - touch.x, point.clientY - touch.y) < 8) return;
    touch.dragging = true;
    event.preventDefault();
    window.__libroTerminalScroll(open.panel.id, touch.y - point.clientY, 0, point.clientX, point.clientY);
    touch.y = point.clientY;
  }, {passive: false});
  screen.addEventListener('touchend', () => { touch = null; });
  screen.addEventListener('touchcancel', () => { touch = null; });
  // The terminal's own wheel input passes; it is not trusted.
  screen.addEventListener('wheel', event => {
    if (!event.isTrusted || !open || !open.el) return;
    event.preventDefault();
    event.stopPropagation();
    window.__libroTerminalScroll(open.panel.id, event.deltaY, event.deltaMode, event.clientX, event.clientY);
  }, {capture: true, passive: false});

  function setFontSize(size) {
    fontSize = Math.min(20, Math.max(8, size));
    try { localStorage.setItem('libro.phone.fontSize', String(fontSize)); } catch (_) {}
    sizeValue.textContent = String(fontSize);
    if (open && open.el) window.__libroTerminalFontSize(open.panel.id, fontSize);
  }
  smaller.onclick = () => setFontSize(fontSize - 1);
  larger.onclick = () => setFontSize(fontSize + 1);
  // Back returns to the list in one step, past the steps a Browser panel's page took in its frame.
  back.onclick = () => {
    if (!history.state || typeof history.state.thread !== 'string') { showList(); return; }
    const index = window.navigation && navigation.currentEntry ? navigation.currentEntry.index : 0;
    if (index > 0) { navigation.traverseTo(navigation.entries()[index - 1].key); return; }
    // Without the Navigation API, history.back() could only step back in the page's frame.
    if (open && open.frame) { history.replaceState(null, '', location.pathname); showList(); return; }
    history.back();
  };
  window.addEventListener('popstate', () => {
    if (finish && !finish.busy) closeSheet();
    if (history.state && history.state.picker) { if (picker.hidden) openPicker(false); return; }
    if (!picker.hidden) { closePicker(); return; }
    const id = hashThread();
    if (threads.some(item => item.id === id)) show(id, '', false); else showList();
  });

  // The page follows the visible area, so the phone keyboard does not cover the terminal and the keys.
  const viewport = window.visualViewport;
  function fitViewport() {
    if (!viewport) return;
    root.style.height = viewport.height + 'px';
    // A phone turned sideways with its keyboard open keeps the terminal: the keys scroll on one row.
    root.dataset.short = String(viewport.height < 300);
    root.style.transform = 'translateY(' + viewport.offsetTop + 'px)';
  }
  if (viewport) { viewport.addEventListener('resize', fitViewport); viewport.addEventListener('scroll', fitViewport); fitViewport(); }

  // While the phone keyboard is open it covers the terminal's top rows instead of making the terminal shorter. A new
  // size makes an agent such as Claude Code draw its screen again, and a screen taller than the terminal then stays
  // on it twice. The keyboard counts as open while the visible area is clearly shorter than the page.
  let fullWidth = 0, fullHeight = 0;
  function fitScreen() {
    const width = screen.clientWidth, height = screen.clientHeight;
    if (!width || !height) return;
    const keyboard = !!viewport && viewport.height < window.innerHeight - 120;
    if (!keyboard || width !== fullWidth || height > fullHeight) { fullWidth = width; fullHeight = height; }
    let hidden = fullHeight - height;
    // A prompt in the covered rows, as in a new shell, makes the terminal shorter after all.
    const input = hidden && open && open.el && open.el.querySelector('.xterm-helper-textarea');
    if (input && input.getBoundingClientRect().top - open.el.getBoundingClientRect().top < hidden) hidden = 0;
    root.style.setProperty('--ph-terminal-height', height + hidden + 'px');
    root.style.setProperty('--ph-terminal-hidden', hidden + 'px');
  }
  if (window.ResizeObserver) new ResizeObserver(fitScreen).observe(screen);

  // A phone that slept or lost its network gives up on the terminal socket; open it again.
  let hiddenAt = 0;
  function reconnect() {
    if (!open || !open.el) return;
    closeTerminal();
    show(open.thread.id, open.panel.id, false);
  }
  window.addEventListener('online', reconnect);
  document.addEventListener('visibilitychange', () => {
    if (document.visibilityState === 'hidden') { hiddenAt = Date.now(); return; }
    if (hiddenAt && Date.now() - hiddenAt > 10000) reconnect();
    refresh();
  });

  window.addEventListener('libro-agent-status', () => { if (open && !menuLayer.hidden) renderTabs(); });
  setInterval(refresh, 4000);

  window.libroPhone = {update, created, failed, preview, finished, web};
  const start = hashThread();
  if (threads.some(item => item.id === start)) {
    // The back gesture returns to the list, not out of Libro.
    history.replaceState(null, '', location.pathname);
    let saved = {};
    try { saved = JSON.parse(sessionStorage.getItem('libro.phone.panel')) || {}; } catch (_) {}
    show(start, saved.thread === start ? saved.panel : '', true);
  } else showList();
})();
