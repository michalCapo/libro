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
  const kindIcon = {agent: 'smart_toy', tool: 'build', terminal: 'terminal', other: 'public'};
  // Keys a phone keyboard lacks, in the order agents need them.
  const keys = [['Esc', '\x1b'], ['Tab', '\t'], ['⇧Tab', '\x1b[Z'], ['↑', '\x1b[A'], ['↓', '\x1b[B'], ['←', '\x1b[D'], ['→', '\x1b[C'], ['Enter', '\r'], ['Ctrl+C', '\x03'], ['1', '1'], ['2', '2'], ['3', '3']];
  let threads = props.threads || [];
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
  const smaller = button('ph-icon', 'Smaller text', icon('text_decrease'));
  const larger = button('ph-icon', 'Larger text', icon('text_increase'));
  bar.append(back, heading, smaller, larger);
  const tabs = node('nav', 'ph-tabs');
  tabs.setAttribute('aria-label', 'Panels');
  const list = node('main', 'ph-list');
  const screen = node('main', 'ph-screen');
  const note = node('div', 'ph-note');
  const keyRow = node('div', 'ph-keys');
  keys.forEach(([label, data]) => {
    const key = button('ph-key', label === 'Enter' ? 'Enter' : label, label);
    key.dataset.key = data;
    keyRow.append(key);
  });
  root.append(bar, tabs, list, screen, note, keyRow);

  function threadStatus(thread) {
    // As on the desktop: done only when no agent works.
    const states = thread.panels.filter(panel => panel.kind === 'agent').map(panelStatus);
    return states.includes('working') ? 'working' : states.includes('done') ? 'done' : '';
  }
  function panelStatus(panel) {
    const live = window.__libroAgentStatuses && window.__libroAgentStatuses[panel.id];
    return live !== undefined && open && open.panel.id === panel.id ? live : panel.status || '';
  }

  function renderList() {
    list.replaceChildren();
    if (!threads.length) {
      const empty = node('div', 'ph-empty');
      empty.append(node('h2', '', 'No open threads'), node('p', '', 'Threads with an agent or tool open in the desktop app show here.'));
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
  }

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
      tab.append(node('span', '', panel.name));
      const status = panelStatus(panel);
      if (status) tab.dataset.status = status;
      tab.setAttribute('aria-current', String(panel.id === open.panel.id));
      tab.onclick = () => show(open.thread.id, panel.id, false);
      tabs.append(tab);
    });
    tabs.hidden = open.thread.panels.length < 2;
  }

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
    open = {thread, panel, el: same ? open.el : null};
    root.dataset.view = 'panel';
    title.textContent = threadTitle(thread);
    subtitle.textContent = thread.title ? threadPlace(thread) : thread.branch ? thread.project || '' : '';
    renderTabs();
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

  function showList() {
    closeTerminal();
    open = null;
    root.dataset.view = 'list';
    title.textContent = 'Libro';
    subtitle.textContent = threads.length ? threads.length + (threads.length === 1 ? ' thread' : ' threads') : '';
    screen.replaceChildren();
    renderList();
  }

  function update(next) {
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
    if (document.visibilityState === 'visible' && window.__ws) __ws.call('phone.list', {sid});
  }

  function sendKeys(data) {
    if (!open || !open.panel.terminal) return;
    window.__libroTerminalInput(open.panel.id, data);
  }

  // Buttons keep the focus where it is, so the phone keyboard stays open.
  keyRow.addEventListener('pointerdown', event => { if (event.target.closest('.ph-key')) event.preventDefault(); });
  keyRow.addEventListener('click', event => {
    const key = event.target.closest('.ph-key');
    if (key) sendKeys(key.dataset.key);
  });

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
    if (open && open.el) window.__libroTerminalFontSize(open.panel.id, fontSize);
  }
  smaller.onclick = () => setFontSize(fontSize - 1);
  larger.onclick = () => setFontSize(fontSize + 1);
  back.onclick = () => { if (history.state && typeof history.state.thread === 'string') history.back(); else showList(); };
  window.addEventListener('popstate', () => {
    const id = hashThread();
    if (threads.some(item => item.id === id)) show(id, '', false); else showList();
  });

  // The page follows the visible area, so the phone keyboard does not cover the terminal and the keys.
  const viewport = window.visualViewport;
  function fitViewport() {
    if (!viewport) return;
    root.style.height = viewport.height + 'px';
    root.style.transform = 'translateY(' + viewport.offsetTop + 'px)';
  }
  if (viewport) { viewport.addEventListener('resize', fitViewport); viewport.addEventListener('scroll', fitViewport); fitViewport(); }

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

  window.addEventListener('libro-agent-status', () => { if (open) renderTabs(); });
  setInterval(refresh, 4000);

  window.libroPhone = {update};
  const start = hashThread();
  if (threads.some(item => item.id === start)) {
    // The back gesture returns to the list, not out of Libro.
    history.replaceState(null, '', location.pathname);
    show(start, '', true);
  } else showList();
})();
