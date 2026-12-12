(function () {
  if (window.libroWorkspace) return;
  const root = document.getElementById('libro-workspace');
  const sid = window.__libroWorkspaceSID;
  let maximized = '';
  let keepBottomHidden = false;
  const dockStates = new Map();
  // Wide windows give the agent a fixed width and tools the rest; a tool narrower than this becomes a side sheet.
  const agentWidths = [720, 840, 960, 1080, 1200];
  const toolMinWidth = 800;
  function agentWidth() { return agentWidths.includes(prefs.agentWidth) ? prefs.agentWidth : 960; }
  function dockState(grid) {
    const key = grid.dataset.workspaceProject;
    if (!dockStates.has(key)) dockStates.set(key, {right:'', hidden:new Set(), bottom:false});
    return dockStates.get(key);
  }
  let prefs = {};
  let leftProject = '';
  try { prefs = JSON.parse(localStorage.getItem('libro.workspace') || '{}') || {}; } catch (_) {}
  // A switch shows at once. Each reply confirms or corrects it through switchSettled.
  const switching = {count:0, shown:null, confirmed:'', selected:'', skeleton:0, expiry:0};
  function setSwitchSkeleton(visible) {
    clearTimeout(switching.skeleton);
    const skeleton = document.getElementById('workspace-switch-skeleton');
    if (skeleton) skeleton.hidden = !visible;
  }
  // An Electron console floats above the page, so hiding its project or covering it does not hide it.
  // Only open consoles close; closing also focuses the page, which would pull focus during the switch.
  function closeLeavingConsoles() {
    const leaving = activeGrid();
    if (leaving) frames(leaving).filter(frame => document.getElementById('devtools-panel-' + frame.dataset.appId)?.classList.contains('hidden') === false).forEach(frame => window.__libroCloseConsole?.(frame.dataset.appId));
  }
  // Without a target, or for a workspace not on the page yet, the current one stays until the reply; only a slow reply shows the skeleton.
  function beginSwitch(target) {
    if (!switching.count++) { switching.confirmed = window.__libroActiveProject; switching.selected = window.__libroSelectedApp; }
    clearTimeout(switching.expiry);
    switching.expiry = setTimeout(() => { switching.count = 0; switchSettled(switching.confirmed); }, 20000);
    setSwitchSkeleton(false);
    if (target !== undefined && document.getElementById('project-main-' + target)) {
      if (target !== window.__libroActiveProject) {
        closeLeavingConsoles();
        // Until the reply selects a panel here, panel commands must not act on the hidden project.
        window.__libroSelectedApp = '';
      }
      switching.shown = target; refresh(); return;
    }
    switching.shown = null;
    switching.skeleton = setTimeout(() => { closeLeavingConsoles(); setSwitchSkeleton(true); }, 300);
  }
  function switchSettled(active) {
    switching.count = Math.max(0, switching.count - 1);
    switching.confirmed = active;
    if (window.__libroSelectedApp) switching.selected = window.__libroSelectedApp;
    // A newer switch is still on its way, so keep showing it. An older reply must
    // not leave panel commands pointed at a panel the user no longer sees.
    if (switching.count) {
      if (switching.shown !== null && !document.getElementById('project-main-' + switching.shown)?.contains(document.getElementById('frame-' + window.__libroSelectedApp))) window.__libroSelectedApp = '';
      refresh(); return;
    }
    clearTimeout(switching.expiry);
    setSwitchSkeleton(false);
    switching.shown = null;
    window.__libroActiveProject = active;
    // A refused switch goes back to the panel it left.
    if (!window.__libroSelectedApp && document.getElementById('project-main-' + active)?.contains(document.getElementById('frame-' + switching.selected))) window.__libroSelectedApp = switching.selected;
    refresh();
  }
  function isCurrentProject(project) {
    if (switching.shown === null) return !!project.isActive;
    const scope = (window.__libroThreads || []).find(thread => thread.id === switching.shown)?.project ?? switching.shown;
    return (project.kind === 'worktree' ? project.name + '/' + project.branch : project.name) === scope;
  }
  const call = (action, data = {}) => {
    if (action === 'project.switch') { acknowledgeProjectActivity(data.name); if (leftProject && data.name === leftProject) leaveProject(''); }
    if (action === 'worktree.switch') acknowledgeProjectActivity(data.project + '/' + data.branch);
    // The server cannot tell which workspaces this page holds when another page shares the session.
    const target = action === 'project.switch' ? data.name : action === 'worktree.switch' ? data.project + '/' + data.branch : undefined;
    if (target !== undefined) data = {...data, rendered:!!document.getElementById('project-main-' + target)};
    const sent = __ws.call(action, {sid, ...data});
    if (sent) {
      if (action === 'project.switch') beginSwitch(data.name);
      else if (action === 'worktree.switch') beginSwitch(data.project + '/' + data.branch);
      else if (action === 'thread.create' || action === 'worktree.create') beginSwitch();
    }
    return sent;
  };
  const applicationRequests = new Map();
  function applicationControl(command, action = 'project.command.agent') {
    return new Promise((resolve, reject) => {
      const request = crypto.randomUUID();
      const timer = setTimeout(() => { applicationRequests.delete(request); reject(new Error('Application control timed out')); }, 25000);
      applicationRequests.set(request, reply => {
        clearTimeout(timer);
        if (reply.error) reject(new Error(reply.error)); else resolve(reply.result);
      });
      try { call(action, {request, ...command}); }
      catch (error) { applicationResult(request, {error:error.message}); }
    });
  }
  function applicationResult(request, reply) {
    const complete = applicationRequests.get(request);
    applicationRequests.delete(request);
    complete?.(reply);
  }
  const node = (tag, cls, text) => { const el = document.createElement(tag); el.className = cls; if (text) el.textContent = text; return el; };
  const button = (label, icon, action) => {
    const el = node('button', 'ws-button'); el.type = 'button'; el.title = label; el.setAttribute('aria-label', label);
    const glyph = node('i', 'material-icons-round', icon); glyph.setAttribute('aria-hidden', 'true'); el.append(glyph); el.onclick = action; return el;
  };
  document.addEventListener('click', event => {
    const trigger = event.target.closest('[data-browser-menu-trigger]');
    if (!trigger) return;
    event.preventDefault();
    const menu = document.getElementById(trigger.getAttribute('popovertarget'));
    if (!menu.togglePopover()) return;
    const rect = trigger.getBoundingClientRect();
    menu.style.left = Math.max(8, Math.min(rect.right - menu.offsetWidth, innerWidth - menu.offsetWidth - 8)) + 'px';
    menu.style.top = Math.max(8, Math.min(rect.bottom + 4, innerHeight - menu.offsetHeight - 8)) + 'px';
    menu.querySelector('button')?.focus();
  });
  document.addEventListener('keydown', event => {
    const menu = event.target.closest('.ws-browser-menu');
    if (!menu || !['ArrowDown', 'ArrowUp', 'Home', 'End'].includes(event.key)) return;
    event.preventDefault();
    const items = [...menu.querySelectorAll('button')].filter(item => !item.disabled);
    const current = items.indexOf(document.activeElement);
    const index = event.key === 'Home' ? 0 : event.key === 'End' ? items.length - 1 : (current + (event.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length;
    items[index]?.focus();
  });
  let sizePicker = null;
  let sizePickerTimer;
  function closeSizePicker() {
    clearTimeout(sizePickerTimer);
    if (sizePicker?.matches(':popover-open')) sizePicker.hidePopover();
    sizePicker = null;
  }
  function openSizePicker(trigger) {
    clearTimeout(sizePickerTimer);
    const picker = document.getElementById(trigger.getAttribute('aria-controls'));
    if (!picker || picker.matches(':popover-open')) return;
    closeSizePicker();
    sizePicker = picker;
    picker.showPopover();
    const rect = trigger.getBoundingClientRect();
    // The rail sits at a window edge, so its picker opens away from that edge.
    const rail = trigger.closest('.ws-tool-rail');
    const left = !rail ? rect.right - picker.offsetWidth : rect.left > innerWidth / 2 ? rect.left - 12 - picker.offsetWidth : rect.right + 12;
    picker.style.left = Math.max(8, Math.min(left, innerWidth - picker.offsetWidth - 8)) + 'px';
    picker.style.top = Math.min(rail ? rect.top : rect.bottom, innerHeight - picker.offsetHeight - 8) + 'px';
    trigger.setAttribute('aria-expanded', 'true');
    picker.ontoggle = () => trigger.setAttribute('aria-expanded', String(picker.matches(':popover-open')));
  }
  document.addEventListener('pointerover', event => {
    const trigger = event.target.closest('[data-size-trigger]');
    if (trigger && event.pointerType !== 'touch') openSizePicker(trigger);
    if (event.target.closest('.ws-size-picker')) clearTimeout(sizePickerTimer);
  });
  document.addEventListener('pointerout', event => {
    if (!event.target.closest('[data-size-badges]')) return;
    if (event.relatedTarget?.closest('[data-size-badges]') === event.target.closest('[data-size-badges]')) return;
    sizePickerTimer = setTimeout(closeSizePicker, 180);
  });
  document.addEventListener('click', event => {
    const trigger = event.target.closest('[data-size-trigger]');
    if (trigger) { event.stopPropagation(); openSizePicker(trigger); }
  });
  document.addEventListener('keydown', event => {
    const trigger = event.target.closest('[data-size-trigger]');
    if (trigger && ['ArrowDown', 'Enter', ' '].includes(event.key)) {
      event.preventDefault();
      openSizePicker(trigger);
      sizePicker?.querySelector('[aria-pressed="true"]')?.focus();
    }
  });
  window.addEventListener('resize', closeSizePicker);
  document.addEventListener('scroll', event => {
    if (!event.target.closest?.('.ws-size-picker')) closeSizePicker();
  }, true);
  function save() { try { localStorage.setItem('libro.workspace', JSON.stringify(prefs)); } catch (_) {} }
  // Threads in the tab row fold the sidebar away and show its list over the panels on demand.
  // Narrow windows always show them; wide ones when the user picks them.
  const narrowWindow = matchMedia('(max-width:1000px)');
  function foldState() {
    const fold = narrowWindow.matches ? 'narrow' : prefs.threadTabs === true ? 'tabs' : '';
    if (fold) root.dataset.fold = fold; else delete root.dataset.fold;
    renderThreadChips();
  }
  const fullHDWindow = matchMedia('(max-width:1920px)');
  function maxPanel(grid = activeGrid()) {
    return grid && frames(grid).find(frame => frame.dataset.dock === 'right' && frame.dataset.dockVisible === 'true' && frame.style.width.endsWith('%'));
  }
  function activeGrid() { return [...document.querySelectorAll('[data-workspace-project]')].find(el => el.parentElement.style.display !== 'none'); }
  function frames(grid) { return [...grid.querySelectorAll(':scope > [data-app-id]')].sort((a, b) => Number(a.style.order) - Number(b.style.order)); }
  function isThread(grid = activeGrid()) { return grid?.dataset.thread === 'true'; }
  function openPlugin(id, dock, trigger, replace = false, add = false, replaceID = '') {
    const plugin = window.__libroPlugins.find(candidate => candidate.id === id);
    if (!plugin || plugin.disabled || plugin.removed || trigger?.disabled) return;
    if (trigger) {
      trigger.disabled = true;
      trigger.setAttribute('aria-busy', 'true');
    }
    // A plain browser cannot embed most sites, so other sites also open in a new tab.
    if (!window.libroElectron && plugin.type === 'url' && /^https?:\/\//i.test(plugin.url || '') && !window.__libroIsLocalPreviewURL?.(plugin.url)) window.open(plugin.url, '_blank', 'noopener');
    const targetDock = dock || plugin.dock;
    const grid = targetDock === 'center' && activeGrid();
    const hasAgent = grid && frames(grid).some(frame => frame.dataset.dock === 'center');
    if (targetDock === 'center' && !replace && !add && isThread() && hasAgent) {
      call('thread.create', {agent:plugin.id, project:window.__libroActiveProject || ''});
    } else call('app.start', {
      replaceAgent: replace,
      replaceID,
      addAgent: add,
      type: plugin.type,
      command: plugin.command || '',
      url: plugin.url || '',
      name: plugin.name,
      plugin: plugin.id,
      dock: targetDock,
      writable: true
    });
    if (trigger) setTimeout(() => {
      if (!trigger.isConnected) return;
      trigger.disabled = false;
      trigger.removeAttribute('aria-busy');
    }, 800);
  }
  function select(id, send = true) {
    if (!document.getElementById('workspace-settings').hidden) closeSettings();
    const frame = document.getElementById('frame-' + id);
    if (!frame) return;
    if (keepBottomHidden && frame.dataset.dock === 'bottom') return;
    const grid = frame.parentElement;
    const state = dockState(grid);
    state.hidden.delete(id);
    if (frame.dataset.dock === 'right') state.right = id;
    if (frame.dataset.dock === 'bottom') { state.bottom = true; state.bottomID = id; }
    window.__libroSelectedApp = id;
    if (maximized && maximized !== id) maximized = '';
    refresh();
    window.__libroScrollToApp(frame);
    if (send) call('app.select', {index:frames(grid).indexOf(frame)});
    requestAnimationFrame(() => {
      const terminal = frame.querySelector('[data-terminal-app]');
      if (terminal && window.__libroFitTerminalFrame) window.__libroFitTerminalFrame(terminal);
      if (window.__libroFocusAppByID) window.__libroFocusAppByID(id);
    });
  }
  function pageToolAgent(grid) {
    const agents = frames(grid).filter(frame => frame.dataset.dock === 'center' && frame.querySelector('[data-terminal-app]'));
    return agents.find(frame => frame.dataset.appId === dockState(grid).agent) || agents[0];
  }
  window.__libroPageToolAgent = browserID => {
    const grid = document.getElementById('frame-' + browserID)?.parentElement;
    return grid ? pageToolAgent(grid)?.dataset.appId || '' : '';
  };
  window.__libroEnsurePageToolAgent = function(browserID, mode) {
    const browser = document.getElementById('frame-' + browserID);
    const grid = browser?.parentElement;
    if (!grid) return false;
    const agent = pageToolAgent(grid);
    if (agent) { window.__libroActiveAgentID = agent.dataset.appId; return true; }
    // Page Tools need the agent beside this browser, so it starts in this checkout.
    launcher('center', () => {
      let attempts = 0;
      const resume = setInterval(() => {
        if (!browser.isConnected || activeGrid() !== grid || ++attempts > 150) { clearInterval(resume); return; }
        const agent = frames(grid).find(frame => frame.dataset.dock === 'center' && frame.querySelector('[data-terminal-app]'));
        if (!agent) return;
        clearInterval(resume);
        window.__libroActiveAgentID = agent.dataset.appId;
        select(browserID);
        window.__libroTogglePageTool?.(browserID, mode);
      }, 200);
    });
    return false;
  };
  function launcher(dock, onLaunch, replace = false, add = false) {
    if (dock === 'bottom') { bottom(); return; }
    let dialog = document.getElementById('workspace-plugin-dialog');
    if (dialog) dialog.remove();
    dialog = node('dialog', 'ws-plugin-dialog'); dialog.id = 'workspace-plugin-dialog'; dialog.setAttribute('aria-label', dock === 'center' ? (replace ? 'Replace agent' : add ? 'New agent panel' : 'New agent session') : 'Open an app');
    // Replace closes only the agent panel that was current when the picker opened.
    const replaceGrid = replace && activeGrid();
    const replaceID = replaceGrid ? currentAgent(replaceGrid)?.dataset.appId || '' : '';
    const searchBar = node('div', 'ws-command-search');
    const search = node('input', 'ws-palette-search'); search.placeholder = dock === 'center' ? 'Search agents…' : 'Search apps…'; search.setAttribute('aria-label', dock === 'center' ? 'Search agents' : 'Search apps'); search.autocomplete = 'off'; search.spellcheck = false;
    const dismiss = node('button', 'ws-command-dismiss'); dismiss.append(node('i', 'material-icons-round', 'close')); dismiss.firstChild.setAttribute('aria-hidden', 'true'); dismiss.type = 'button'; dismiss.setAttribute('aria-label', 'Close app launcher'); dismiss.onclick = () => dialog.close();
    searchBar.append(node('i', 'material-icons-round', 'search'), search, dismiss); dialog.append(searchBar);
    const list = window.__libroPlugins.filter(plugin => {
      if (plugin.disabled || plugin.removed) return false;
      if (dock === 'center') return plugin.dock === 'center' && plugin.type === 'terminal';
      if (dock === 'right') return plugin.dock !== 'center';
      return true;
    });
    const entries = node('div', 'ws-plugin-list');
    list.forEach(plugin => {
      const entry = node('button', 'ws-plugin-entry'); entry.type = 'button'; const icon = node('i', 'material-icons-round', plugin.type === 'url' ? 'language' : 'terminal'); icon.setAttribute('aria-hidden', 'true'); const copy = node('span', 'ws-plugin-copy'); copy.append(node('span', '', plugin.name), node('small', '', plugin.description || plugin.command || 'Browser app')); entry.append(icon, copy); applyToolIcon(entry, plugin);
      if (toolKeys[plugin.id]) { const key = node('kbd', 'ws-plugin-key', toolKeys[plugin.id]); key.setAttribute('aria-hidden', 'true'); entry.append(key); entry.setAttribute('aria-keyshortcuts', toolKeys[plugin.id].replace(/Ctrl/g, 'Control')); }
      entry.onclick = () => { dialog.close(); openPlugin(plugin.id, dock, entry, replace, add, replaceID); onLaunch?.(); }; entries.append(entry);
    });
    dialog.append(entries);
    let active = 0;
    const visibleEntries = () => [...entries.children].filter(entry => !entry.hidden);
    const highlight = () => { visibleEntries().forEach((entry, index) => entry.dataset.selected = String(index === active)); };
    const noResults = node('p', 'ws-palette-empty', 'No matching apps'); noResults.hidden = true; dialog.append(noResults);
    search.oninput = () => {
      const query = search.value.trim().toLowerCase();
      [...entries.children].forEach(entry => entry.hidden = !entry.querySelector('.ws-plugin-copy > span').textContent.toLowerCase().includes(query));
      active = 0; noResults.hidden = visibleEntries().length > 0; highlight();
    };
    search.onkeydown = event => {
      const visible = visibleEntries();
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
        event.preventDefault(); active = Math.max(0, Math.min(visible.length - 1, active + (event.key === 'ArrowDown' ? 1 : -1))); highlight(); visible[active]?.scrollIntoView({block:'nearest'});
      } else if (event.key === 'Enter') { event.preventDefault(); visible[active]?.click(); }
    };
    highlight();
    dialog.append(node('div', 'ws-command-footer', '↑ ↓ Navigate · Enter open · Esc close'));
    root.append(dialog); dialog.showModal(); search.focus();
    // Page tool keys open this from a browser panel; DOM focus alone does not take native keyboard focus back from it.
    window.libroElectron?.focusWorkspace?.().then(() => { if (dialog.open) search.focus(); }).catch(() => {});
    dialog.addEventListener('click', e => { if (e.target === dialog) { const rect = dialog.getBoundingClientRect(); if (e.clientX < rect.left || e.clientX > rect.right || e.clientY < rect.top || e.clientY > rect.bottom) dialog.close(); } });
  }
  function empty(zone, grid) {
    const el = node('section', 'ws-empty'); el.dataset.zone = zone;
    const center = zone === 'center';
    const standalone = (window.__libroThreads || []).some(thread => thread.id === grid.dataset.workspaceProject);
    // A closed thread, or a project whose thread was removed, no longer offers agents here.
    const closed = center && closedWorkspace(grid.dataset.workspaceProject); el.dataset.closed = String(closed);
    if (closed) {
      const left = grid.dataset.workspaceProject === leftProject;
      el.append(node('h1', '', left ? 'What are we building?' : 'Thread closed'), node('p', '', (left ? 'Pick a project on the left' : 'Click it in the list to open it again') + (toolKeys['new-thread'] ? ' or press ' + toolKeys['new-thread'] + ' for a new thread.' : '.')));
      return el;
    }
    const heading = node(center ? 'h1' : 'h2', '', center ? (standalone ? 'What would you like to do in ' : 'What are we building on ') : zone === 'right' ? 'Tools for your workspace' : 'Your project terminal');
    if (center && grid.dataset.projectLabel) heading.append(node('span', 'ws-project-accent', grid.dataset.projectLabel), document.createTextNode('?'));
    else if (center) heading.textContent = heading.textContent.replace(/ on $/, '?');
    el.append(heading);
    const branch = center ? mainBranch(grid) : ''; el.dataset.branch = branch;
    const description = node('p', '', center ? (standalone ? 'Explore an idea or work on your computer and servers.' : branch ? 'Agents work directly on ' + branch + '.' + (toolKeys['new-thread'] ? ' Press ' + toolKeys['new-thread'] + ' for a new thread.' : '') : 'Start an agent in this project. Your tools and terminals stay close by.') : zone === 'right' ? 'Open a browser, repository tool, or terminal.' : 'Run commands without leaving your agent.');
    el.append(description);
    const actions = node('div', 'ws-agent-actions');

    (center ? window.__libroPlugins.filter(p => p.dock === 'center' && p.type === 'terminal' && !p.disabled && !p.removed).slice(0, 3).map(p => p.id) : zone === 'right' ? ['browser', 'lazyrepo', 'terminal'] : ['terminal']).forEach((id, index) => {
      const plugin = window.__libroPlugins.find(p => p.id === id);
      if (!plugin || plugin.disabled || plugin.removed) return;
      const launch = node('button', 'ws-launch', plugin.name);
      launch.type = 'button';
      if (center) { launch.dataset.agentShortcut = String(index + 1); launch.setAttribute('aria-keyshortcuts', String(index + 1)); launch.title = 'Press ' + (index + 1); }
      launch.onclick = () => openPlugin(id, zone, launch, center);
      actions.append(launch);
    });
    const more = node('button', 'ws-launch', center ? 'Other agent…' : 'More…'); more.type = 'button'; more.onclick = () => launcher(zone, undefined, center); actions.append(more); el.append(actions);
    return el;
  }
  // The checked-out branch of a project's main folder.
  function mainBranch(grid) {
    const project = (window.__libroProjects || []).find(project => project.kind === 'project' && project.name === grid.dataset.workspaceProject && project.isGit);
    return project?.currentBranch || '';
  }
  function dialogKeys(dialog, form, submit, cancel) {
    dialog.addEventListener('keydown', event => {
      if (event.isComposing || event.ctrlKey || event.altKey || event.metaKey || event.shiftKey) return;
      if (event.key === 'Escape') {
        event.preventDefault(); event.stopImmediatePropagation();
        if (!event.repeat && !cancel.disabled) cancel.click();
      } else if (event.key === 'Enter' && !['TEXTAREA', 'SELECT'].includes(event.target.tagName)) {
        event.preventDefault(); event.stopImmediatePropagation();
        // With the action finished, Enter closes through the focused Done button.
        if (event.repeat) return;
        // Enter on a focused Cancel cancels; it never runs the action.
        if (event.target === cancel) { if (!cancel.disabled) cancel.click(); } else if (!submit.disabled) form.requestSubmit(submit);
      }
    }, true);
  }
  function projectSettings(name) {
    const project = (window.__libroProjects || []).find(p => (p.kind === 'worktree' ? p.name + '/' + p.branch : p.name) === name);
    if (!project) return;
    document.getElementById('project-command-dialog')?.remove();
    const dialog = node('dialog', 'ws-plugin-dialog ws-project-command-dialog'); dialog.id = 'project-command-dialog';
    dialog.setAttribute('aria-labelledby', 'project-command-title');
    const heading = node('h2', '', project.displayName || project.name); heading.id = 'project-command-title';
    const form = node('form', '');
    const inheritedCommand = project.kind === 'worktree' && project.applicationMode === 'thread' && !project.command
      ? (window.__libroProjects || []).find(p => p.kind === 'project' && p.name === project.name)?.command || '' : '';
    const label = node('label', '', 'Start command'); label.htmlFor = 'project-command-input';
    const input = node('input', 'ws-agent-command'); input.id = 'project-command-input'; input.value = project.command || inheritedCommand; input.placeholder = project.kind === 'worktree' && project.applicationMode === 'thread' ? 'Inherit project start command' : 'air or bun src/dev.ts'; input.autocomplete = 'off'; input.spellcheck = false;
    const help = node('p', 'ws-settings-status', 'Per-thread apps run in their worktree. Use $PORT in the command (for example: npm run dev -- --port "$PORT"). Blank thread commands inherit the project command. ' + (toolKeys['run-project'] || 'Start / restart application') + ' starts or restarts it; ' + (toolKeys['stop-project'] || 'Stop application') + ' stops it. You can also use Ctrl+C in the terminal.'); help.id = 'project-command-help'; input.setAttribute('aria-describedby', help.id);
    const modeLabel = node('label', '', 'Application mode (all project threads)'); modeLabel.htmlFor = 'project-application-mode';
    const mode = node('select', 'ws-agent-command'); mode.id = 'project-application-mode';
    [['shared', 'Shared application'], ['thread', 'Application per thread']].forEach(([value, text]) => { const option = node('option', '', text); option.value = value; mode.append(option); });
    mode.value = project.applicationMode || 'thread';
    const portLabel = node('label', '', 'Port for this thread'); portLabel.htmlFor = 'project-application-port';
    const port = node('input', 'ws-agent-command'); port.id = 'project-application-port'; port.type = 'number'; port.min = '1'; port.max = '65535'; port.placeholder = 'Automatic'; port.value = project.applicationPort || '';
    const syncMode = () => { portLabel.hidden = port.hidden = mode.value !== 'thread'; port.disabled = mode.value !== 'thread'; }; mode.onchange = syncMode; syncMode();
    // A project can be renamed here too; the name only changes in Libro, never the folder.
    const rename = project.kind === 'project' ? node('input', 'ws-agent-command') : null;
    const actions = node('div', 'ws-agent-actions');
    const cancel = node('button', 'ws-launch', 'Cancel'); cancel.type = 'button'; cancel.onclick = () => dialog.close();
    const submit = node('button', 'ws-launch', 'Save'); submit.type = 'submit';
    actions.append(cancel, submit);
    if (rename) {
      const renameLabel = node('label', '', 'Name'); renameLabel.htmlFor = 'project-name-input';
      rename.id = 'project-name-input'; rename.value = project.displayName || project.name; rename.autocomplete = 'off'; rename.spellcheck = false;
      const renameHelp = node('p', 'ws-settings-status', 'Only changes the name in Libro. The folder stays at ' + project.path + '. Leave blank to use the folder name.'); renameHelp.id = 'project-name-help'; rename.setAttribute('aria-describedby', renameHelp.id);
      form.append(renameLabel, rename, renameHelp);
    }
    form.append(modeLabel, mode, label, input, help, portLabel, port);
    if (project.applicationURL) { const link = node('a', '', project.applicationURL); link.href = project.applicationURL; link.target = '_blank'; link.rel = 'noopener'; form.append(link); }
    form.append(actions);
    form.onsubmit = event => {
      event.preventDefault();
      // Compare with the saved name, which a rename from an earlier failed save may have changed.
      const saved = (window.__libroProjects || []).find(p => p.kind === 'project' && p.name === project.name) || project;
      if (rename && rename.value !== (saved.displayName || saved.name)) call('project.rename', {name, label:rename.value});
      call('project.command.save', {name, command:mode.value === 'thread' && inheritedCommand && input.value === inheritedCommand ? '' : input.value, mode:mode.value, port:port.value});
    };
    dialogKeys(dialog, form, submit, cancel);
    dialog.append(heading, form); root.append(dialog); dialog.showModal(); (rename || input).focus();
  }
  // Renaming changes only the name Libro shows; the folder and its path stay the same.
  function renameProject(name) {
    const project = (window.__libroProjects || []).find(p => p.kind === 'project' && p.name === name);
    if (!project) return;
    document.getElementById('project-rename-dialog')?.remove();
    const dialog = node('dialog', 'ws-plugin-dialog ws-project-command-dialog'); dialog.id = 'project-rename-dialog';
    dialog.setAttribute('aria-labelledby', 'project-rename-title');
    const heading = node('h2', '', 'Rename project'); heading.id = 'project-rename-title';
    const form = node('form', '');
    const label = node('label', '', 'Name'); label.htmlFor = 'project-rename-input';
    const input = node('input', 'ws-agent-command'); input.id = 'project-rename-input'; input.value = project.displayName || project.name; input.autocomplete = 'off'; input.spellcheck = false;
    const help = node('p', 'ws-settings-status', 'Only changes the name in Libro. The folder stays at ' + project.path + '. Leave blank to use the folder name.'); help.id = 'project-rename-help'; input.setAttribute('aria-describedby', help.id);
    const actions = node('div', 'ws-agent-actions');
    const cancel = node('button', 'ws-launch', 'Cancel'); cancel.type = 'button'; cancel.onclick = () => dialog.close();
    const submit = node('button', 'ws-launch', 'Rename'); submit.type = 'submit';
    actions.append(cancel, submit); form.append(label, input, help, actions);
    form.onsubmit = event => { event.preventDefault(); dialog.close(); call('project.rename', {name, label:input.value}); };
    dialog.addEventListener('close', () => dialog.remove());
    dialogKeys(dialog, form, submit, cancel);
    dialog.append(heading, form); root.append(dialog); dialog.showModal(); input.select();
  }
  // Typed text stays until the user changes it; blank hands the line back to the agent.
  function updateDescription(workspace, current) {
    document.getElementById('thread-description-dialog')?.remove();
    const dialog = node('dialog', 'ws-plugin-dialog ws-project-command-dialog'); dialog.id = 'thread-description-dialog';
    dialog.setAttribute('aria-labelledby', 'thread-description-title');
    const heading = node('h2', '', 'Update description'); heading.id = 'thread-description-title';
    const form = node('form', '');
    const label = node('label', '', 'Description'); label.htmlFor = 'thread-description-input';
    const input = node('input', 'ws-agent-command'); input.id = 'thread-description-input'; input.value = current; input.autocomplete = 'off';
    const help = node('p', 'ws-settings-status', 'The agent will not change this text. Leave blank to let the agent write it again.'); help.id = 'thread-description-help'; input.setAttribute('aria-describedby', help.id);
    const actions = node('div', 'ws-agent-actions');
    const cancel = node('button', 'ws-launch', 'Cancel'); cancel.type = 'button'; cancel.onclick = () => dialog.close();
    const submit = node('button', 'ws-launch', 'Update'); submit.type = 'submit';
    actions.append(cancel, submit); form.append(label, input, help, actions);
    form.onsubmit = event => { event.preventDefault(); dialog.close(); call('thread.description', {name:workspace, description:input.value}); };
    dialog.addEventListener('close', () => dialog.remove());
    dialogKeys(dialog, form, submit, cancel);
    dialog.append(heading, form); root.append(dialog); dialog.showModal(); input.select();
  }
  let finishDialog = null;
  // A removed thread lands on its project. That project row stays hidden until the project is opened again.
  function closedWorkspace(id) {
    return !!leftProject && id === leftProject || (window.__libroThreads || []).some(thread => thread.id === id && thread.archived) ||
      (window.__libroProjects || []).some(p => p.kind === 'worktree' && p.closed && p.name + '/' + p.branch === id);
  }
  function leaveProject(name) {
    leftProject = name;
    document.querySelectorAll('#workspace-project-list>.ws-project-group').forEach(group => { group.dataset.left = String(group.dataset.projectName === name); });
    schedule();
  }
  function finishThread(name = window.__libroActiveProject, discard = false, method = 'merge') {
    const projects = window.__libroProjects || [];
    // A thread on the project's own checkout can only be discarded; its branch stays.
    const checkout = discard && projects.find(p => p.kind !== 'worktree' && p.name === name && p.isGit && p.currentBranch);
    const project = checkout ? {...checkout, branch:checkout.currentBranch} : projects.find(p => p.kind === 'worktree' && p.name + '/' + p.branch === name);
    if (!project) { window.__libroShowToast?.('Select a worktree thread first', '', 'error'); return; }
    if (finishDialog?.busy) return;
    finishDialog?.dialog.remove();
    const dialog = node('dialog', 'ws-plugin-dialog ws-finish-dialog'); dialog.setAttribute('aria-labelledby', 'finish-thread-title');
    const title = node('h2', '', discard ? 'Discard thread' : method === 'pr' ? 'Create draft PR' : method === 'squash' ? 'Squash thread' : 'Merge thread'); title.id = 'finish-thread-title';
    const source = node('p', 'ws-finish-source', project.branch);
    const form = node('form', '');
    const field = (text, input, id) => { input.id = id; const label = node('label', '', text); label.htmlFor = id; form.append(label, input); return label; };
    const base = node('select', 'ws-agent-command'); const baseLabel = field('Destination branch', base, 'finish-thread-base');
    const summary = node('pre', 'ws-finish-summary', 'Loading changes…'); summary.setAttribute('aria-label', 'Changes to integrate');
    const summaryLabel = node('p', 'ws-finish-dirty-label');
    const dirty = node('div', 'ws-finish-dirty'); dirty.hidden = true; form.append(summaryLabel, summary, dirty);
    const message = node('input', 'ws-agent-command'); message.value = project.branch; message.maxLength = 200;
    const messageLabel = field('Commit message', message, 'finish-thread-message');
    const body = node('textarea', 'ws-agent-command'); body.rows = 3; const bodyLabel = field('Pull request description', body, 'finish-thread-body');
    const note = node('p', 'ws-settings-status');
    const status = node('p', 'ws-finish-status'); status.setAttribute('role', 'status'); status.setAttribute('aria-live', 'polite');
    const actions = node('div', 'ws-agent-actions');
    const cancel = node('button', 'ws-launch', 'Cancel'); cancel.type = 'button'; cancel.onclick = () => dialog.close();
    const discardLabel = checkout ? 'Discard and close thread' : 'Discard and remove thread';
    const submit = node('button', 'ws-launch', discard ? discardLabel : 'Merge and remove thread'); submit.type = 'submit'; submit.disabled = true; submit.classList.toggle('ws-launch-danger', discard);
    actions.append(cancel, submit); form.append(note, status, actions); dialog.append(title, source, form); root.append(dialog);
    // A discard first checks for changes; with nothing to lose it runs without asking.
    const state = {name, dialog, form, base, method, summary, dirty, status, submit, cancel, info:null, busy:false, request:'', discard, checkout:!!checkout, quick:discard}; finishDialog = state;
    function update() {
      const pr = !discard && method === 'pr';
      // An agent merged this thread, so removing it loses no commits and is not a discard.
      const merged = discard && !!state.info?.mergedBase;
      if (discard) title.textContent = merged ? 'Remove merged thread' : 'Discard thread';
      submit.classList.toggle('ws-launch-danger', discard && !merged);
      base.hidden = baseLabel.hidden = discard;
      message.hidden = messageLabel.hidden = discard || method === 'merge'; messageLabel.textContent = pr ? 'Pull request title' : 'Commit message';
      body.hidden = bodyLabel.hidden = !pr;
      summaryLabel.hidden = discard; summaryLabel.textContent = pr ? 'Commits to push' : 'Commits to merge';
      note.textContent = merged ? 'Removes this thread, its branch, and its worktree folder, including ignored files. Stops its processes. Shared applications stay running.' : pr ? 'Pushes this branch to origin and creates a draft PR using GitHub CLI. The thread and worktree stay open.' : checkout ? 'Permanently deletes uncommitted changes and new files in this folder. Stops its processes and closes the thread. The branch, its commits and ignored files stay.' : discard ? 'Permanently deletes this thread, its branch, and its worktree folder, including uncommitted and ignored files. Stops its processes. Shared applications stay running.' : 'After a successful merge, stops this thread’s processes and removes the thread, its branch, and its worktree folder, including ignored files. Shared applications stay running. Conflicts keep the thread open.';
      // The preview found conflicts, so the action asks the thread's agent to fix them instead of merging.
      const fix = !discard && !pr && !!state.agentMerge;
      if (fix) note.textContent = 'Merging would conflict in the files listed above, so nothing is merged now. The thread’s agent merges the destination branch into this thread and resolves the conflicts; the destination stays unchanged. Then finish the thread again.';
      const info = state.info;
      const blocker = !info ? 'Loading changes…' : discard ? (state.wasMerged && !merged ? 'This thread changed, so removing it could lose work. Cancel and open Discard thread again to review it.' : '') : pr ? (info.dirty ? 'Commit or stash this thread’s changes first.' : !info.targetHead ? 'Choose a destination branch.' : '') : info.blocker;
      status.textContent = [state.error, blocker].filter(Boolean).join(" ");
      submit.textContent = merged ? 'Remove thread' : discard ? discardLabel : pr ? 'Push branch and create draft PR' : fix ? 'Ask agent to fix conflicts' : method === 'squash' ? 'Squash and remove thread' : 'Merge and remove thread';
      submit.disabled = state.busy || !info || !!blocker || (pr && !message.value.trim());
      // The action takes focus once the changes load, unless a text field has it.
      if (!submit.disabled && !state.focused && !['INPUT', 'TEXTAREA'].includes(document.activeElement?.tagName)) { state.focused = true; submit.focus(); }
    }
    function preview() {
      state.info = null; state.agentMerge = null; state.request = crypto.randomUUID(); summary.textContent = 'Loading changes…'; dirty.replaceChildren(); dirty.hidden = true; update();
      call('thread.finish.preview', {name, base:base.value, request:state.request});
    }
    function show() {
      if (dialog.open) return;
      dialog.showModal();
      // A browser panel can keep native keyboard focus; take it back so the keys reach the dialog.
      window.libroElectron?.focusWorkspace?.().then(() => { if (dialog.open) (dialog.contains(document.activeElement) ? document.activeElement : submit).focus(); }).catch(() => {});
    }
    state.update = update; state.preview = preview; state.show = show;
    // An error from the previous destination does not apply to the new one.
    base.onchange = () => { state.error = ''; preview(); }; message.oninput = update;
    dialog.addEventListener('cancel', event => { if (state.busy) event.preventDefault(); });
    dialog.addEventListener('close', () => { if (finishDialog === state) finishDialog = null; dialog.remove(); });
    form.onsubmit = event => {
      event.preventDefault(); if (submit.disabled || state.busy) return;
      // Clicking the action is the confirmation, so the request goes to the agent without a second dialog.
      if (!discard && method !== 'pr' && state.agentMerge) { sendAgentMerge(state, state.agentMerge, status); return; }
      state.busy = true; state.error = "";
      const info = state.info;
      form.querySelectorAll('input,select,textarea,button').forEach(control => { control.disabled = true; });
      status.textContent = checkout ? 'Discarding changes…' : discard ? 'Removing thread…' : method === 'pr' ? 'Pushing branch and creating draft PR…' : 'Merging and removing thread…';
      call('thread.finish', {name, base:info.base, method:discard ? (info.mergedBase ? 'cleanup' : 'discard') : method, sourceHead:info.sourceHead, targetHead:info.targetHead, message:message.value, body:body.value});
    };
    dialogKeys(dialog, form, submit, cancel);
    if (!discard) show();
    preview();
  }
  const fileState = code => code === '??' ? 'new' : /U|AA|DD/.test(code) ? 'conflict' : code.includes('D') ? 'deleted' : code.includes('R') ? 'renamed' : code.includes('C') ? 'copied' : code.includes('A') ? 'added' : 'modified';
  // Lists the uncommitted files that block the action: the thread's, and for a merge also the destination checkout's.
  function finishDirty(state, info) {
    const lists = state.discard ? [] : [[info.dirtyFiles, 'Uncommitted in this thread (' + info.branch + ')'], ...(state.method === 'pr' ? [] : [[info.targetFiles, 'Uncommitted in ' + info.base + ' (' + info.targetPath + ')']])];
    state.dirty.replaceChildren();
    lists.filter(([files]) => files?.length).forEach(([files, label]) => {
      const rows = files.map(file => fileState(file.code).padEnd(10) + file.path);
      const list = node('pre', 'ws-finish-summary', rows.join('\n')); list.setAttribute('aria-label', label);
      state.dirty.append(node('p', 'ws-finish-dirty-label', label + ': ' + rows.length + (rows.length === 1 ? ' file' : ' files')), list);
    });
    state.dirty.hidden = !state.dirty.children.length;
  }
  function finishThreadPreview(request, reply) {
    const state = finishDialog; if (!state || state.request !== request || state.busy) return;
    if (reply.error) { state.status.textContent = reply.error; state.summary.textContent = ''; state.show(); return; }
    state.info = reply.info; state.agentMerge = reply.agentMerge || null;
    // A refused removal must never turn Enter into a discard of the new work.
    if (reply.info.mergedBase) state.wasMerged = true;
    // Nothing would be lost: no uncommitted files and, for a worktree, no commits beyond its destination.
    if (state.quick && !reply.info.mergedBase && !reply.info.dirty && (state.checkout || (reply.info.targetHead && !reply.info.summary))) {
      state.quick = false; state.update(); state.form.requestSubmit(); return;
    }
    state.quick = false; state.show();
    state.base.replaceChildren();
    const placeholder = node('option', '', 'Choose a destination…'); placeholder.value = ''; state.base.append(placeholder);
    (reply.info.branches || []).forEach(branch => { const option = node('option', '', branch); option.value = branch; state.base.append(option); });
    state.base.value = reply.info.base;
    state.summary.textContent = reply.info.mergedBase && state.discard ? 'All commits are already in ' + reply.info.mergedBase + '.' : state.discard ? (reply.info.dirty || (state.checkout ? 'No uncommitted changes.' : 'No uncommitted changes. Committed work will not be merged.')) : (reply.info.summary || 'No commits to merge.');
    finishDirty(state, reply.info);
    state.update();
  }
  function finishThreadResult(name, reply) {
    const state = finishDialog; if (!state || state.name !== name) return;
    state.busy = false;
    if (reply.error) {
      state.show();
      state.form.querySelectorAll('input,select,textarea,button').forEach(control => { control.disabled = false; });
      state.error = reply.error; state.focused = false; state.preview();
      if (reply.agentMerge) confirmAgentMerge(state, reply.agentMerge);
      return;
    }
    if (reply.url) {
      state.status.replaceChildren(node('span', '', 'Draft PR created. Thread kept open. '));
      const url = reply.url.split('\n').find(line => /^https:\/\//.test(line));
      if (url) { const link = node('a', '', 'Open pull request'); link.href = url; link.target = '_blank'; link.rel = 'noopener'; state.status.append(link); }
      state.cancel.disabled = false; state.cancel.textContent = 'Done'; state.cancel.focus(); return;
    }
    // A quick discard never opened its dialog, so closing it would not remove it.
    if (state.dialog.open) state.dialog.close(); else { finishDialog = null; state.dialog.remove(); }
    threadRemoved();
    window.__libroShowToast?.(reply.warning || (state.checkout ? 'Changes discarded and thread closed' : 'Thread removed'), '', reply.warning ? 'error' : 'success');
  }
  // A removed thread lands on a project whose row then hides, so the first open thread shown takes its place.
  function threadRemoved() {
    leaveProject(window.__libroActiveProject);
    sidebarRows('.ws-thread-row,.ws-project-item[data-panels=true]>.ws-project-row')
      .find(row => row.dataset.closed !== 'true' && row.parentElement.dataset.archived !== 'true' && !row.closest('.ws-project-group[data-left=true]>.ws-project-item') && row.checkVisibility())?.click();
  }
  function confirmAgentMerge(state, request) {
    const dialog = node('dialog', 'ws-plugin-dialog ws-finish-dialog'); dialog.setAttribute('aria-labelledby', 'agent-merge-title');
    const heading = node('h2', '', 'Ask the agent to fix the conflicts?'); heading.id = 'agent-merge-title';
    const description = node('p', '', 'The merge failed. Ask this thread’s agent to resolve the conflicts in its worktree? Then finish the thread again. Your thread and worktree will stay open.');
    const status = node('p', 'ws-finish-status'); status.setAttribute('role', 'status');
    const form = node('form', ''); const actions = node('div', 'ws-agent-actions');
    const cancel = node('button', 'ws-launch', 'Cancel'); cancel.type = 'button'; cancel.onclick = () => dialog.close();
    const submit = node('button', 'ws-launch', 'Ask agent to fix'); submit.type = 'submit';
    actions.append(cancel, submit); form.append(status, actions); dialog.append(heading, description, form); root.append(dialog);
    form.onsubmit = event => {
      event.preventDefault(); if (submit.disabled) return;
      if (sendAgentMerge(state, request, status)) { submit.disabled = true; dialog.close(); }
    };
    dialog.addEventListener('close', () => dialog.remove());
    dialogKeys(dialog, form, submit, cancel); dialog.showModal(); submit.focus();
  }
  // Sends the conflict fix to the thread's own agent and closes the finish dialog.
  function sendAgentMerge(state, request, status) {
    if (!request.appID || !window.__libroSendPageToolPrompt?.(request.prompt, true, request.appID)) {
      // The agent is looked up when the preview loads, so a new agent needs a new dialog.
      status.textContent = 'Start an agent in this thread, then open this dialog again.'; return false;
    }
    state.dialog.close();
    call('project.switch', {name:request.workspace});
    window.__libroShowToast?.('Merge request sent to the thread’s agent', '', 'success');
    return true;
  }
  // Ctrl+Q on a thread with nothing to close asks what to do with the thread itself.
  function confirmThreadQuit({name, source, note, discardLabel, discard}) {
    const dialog = node('dialog', 'ws-plugin-dialog ws-finish-dialog'); dialog.setAttribute('aria-labelledby', 'thread-quit-title');
    const heading = node('h2', '', 'Close or discard this thread?'); heading.id = 'thread-quit-title';
    const description = node('p', '', note);
    const form = node('form', ''); const actions = node('div', 'ws-agent-actions');
    const cancel = node('button', 'ws-launch', 'Cancel'); cancel.type = 'button'; cancel.onclick = () => dialog.close();
    const close = node('button', 'ws-launch', 'Close thread'); close.type = 'button'; close.onclick = () => { dialog.close(); call('project.close', {name}); };
    const submit = node('button', 'ws-launch ws-launch-danger', discardLabel); submit.type = 'submit';
    actions.append(cancel, close, submit); form.append(actions);
    dialog.append(heading, node('p', 'ws-finish-source', source), description, form, node('div', 'ws-command-footer', 'Esc cancel · Space close · Enter discard')); root.append(dialog);
    form.onsubmit = event => { event.preventDefault(); dialog.close(); discard(); };
    // Space closes the thread from any button, so it must not also press the focused one.
    const space = event => { if (event.key !== ' ' || event.ctrlKey || event.altKey || event.metaKey || event.shiftKey) return; event.preventDefault(); event.stopImmediatePropagation(); if (event.type === 'keydown' && !event.repeat) close.click(); };
    dialog.addEventListener('keydown', space, true); dialog.addEventListener('keyup', space, true);
    dialog.addEventListener('close', () => dialog.remove());
    dialogKeys(dialog, form, submit, cancel); dialog.showModal(); submit.focus();
    // A hidden browser panel can keep native keyboard focus; take it back so the keys reach the dialog.
    window.libroElectron?.focusWorkspace?.().then(() => { if (dialog.open) submit.focus(); }).catch(() => {});
  }
  function threadActions(project) {
    const name = project.name + '/' + project.branch;
    return [
      {label:'Update description…', icon:'edit', run:() => updateDescription(name, project.title || '')},
      {label:'Close thread', icon:'close', description:'Stop processes and close all panels; keep files, branch and worktree', run:() => call('project.close', {name})},
      {label:'Merge thread…', icon:'merge', run:() => finishThread(name)},
      {label:'Squash thread…', icon:'compress', run:() => finishThread(name, false, 'squash')},
      {label:'Create draft PR…', icon:'open_in_new', run:() => finishThread(name, false, 'pr')},
      {label:'Thread settings', icon:'settings', run:() => projectSettings(name)},
      {label:'Rename project…', icon:'edit', run:() => renameProject(project.name)},
      {label:'Discard thread…', icon:'delete_outline', description:'Delete the thread; shows Remove instead when it is already merged', run:() => finishThread(name, true), danger:true},
    ];
  }
  // Agent threads are not projects; they get the actions that need no project.
  function agentThreadActions(thread) {
    return [
      // Child threads keep the name their parent chose.
      ...(thread.managed ? [] : [{label:'Update description…', icon:'edit', run:() => updateDescription(thread.id, thread.name === 'New thread' ? '' : thread.name)}]),
      {label:'Close thread', icon:'close', description:'Stop processes and close all panels; keep it in the list', run:() => call('project.close', {name:thread.id})},
      // Child threads belong to a project and leave with it.
      ...(thread.project ? [] : [{label:'Discard thread…', icon:'delete_outline', description:'Remove it from the list for good', run:() => confirmDiscardThread(thread), danger:true}]),
    ];
  }
  function confirmDiscardThread(thread) {
    const dialog = node('dialog', 'ws-plugin-dialog ws-finish-dialog'); dialog.setAttribute('aria-labelledby', 'thread-discard-title');
    const heading = node('h2', '', 'Discard this thread?'); heading.id = 'thread-discard-title';
    const description = node('p', '', 'Stops its processes and removes it from the list for good. Its agent session can’t be reopened from Libro.');
    const form = node('form', ''); const actions = node('div', 'ws-agent-actions');
    const cancel = node('button', 'ws-launch', 'Cancel'); cancel.type = 'button'; cancel.onclick = () => dialog.close();
    const submit = node('button', 'ws-launch ws-launch-danger', 'Discard thread'); submit.type = 'submit';
    actions.append(cancel, submit); form.append(actions); dialog.append(heading, node('p', 'ws-finish-source', thread.name), description, form); root.append(dialog);
    form.onsubmit = event => { event.preventDefault(); dialog.close(); call('thread.discard', {id:thread.id}); };
    dialog.addEventListener('close', () => dialog.remove());
    dialogKeys(dialog, form, submit, cancel); dialog.showModal(); submit.focus();
    window.libroElectron?.focusWorkspace?.().then(() => { if (dialog.open) submit.focus(); }).catch(() => {});
  }
  // Discard the selected thread: a worktree or the project's own checkout, or an agent thread without a project.
  function discardThread() {
    const active = window.__libroActiveProject;
    const thread = (window.__libroThreads || []).find(thread => thread.id === active);
    if (thread && !thread.project) confirmDiscardThread(thread);
    else finishThread(active, true);
  }
  function threadActionPalette() {
    const project = (window.__libroProjects || []).find(p => (p.kind === 'worktree' ? p.name + '/' + p.branch : p.name) === window.__libroActiveProject);
    const thread = !project && (window.__libroThreads || []).find(thread => thread.id === window.__libroActiveProject);
    if (!project && !thread) { window.__libroShowToast?.('Select a thread first', '', 'error'); return; }
    const actions = thread ? agentThreadActions(thread) : project.kind === 'worktree' ? threadActions(project) : [{label:'Update description…', icon:'edit', run:() => updateDescription(project.name, project.title || '')}, {label:'Thread settings', icon:'settings', run:() => projectSettings(project.name)}, {label:'Rename project…', icon:'edit', run:() => renameProject(project.name)}];
    const name = project ? project.name : thread.project;
    actions.unshift({label:'New thread', icon:'add', description:name ? 'Create a new thread in ' + name : 'Create a new thread', run:() => newThread(name || undefined)});
    if (project && project.kind !== 'worktree') {
      actions.push({label:'Close thread', icon:'close', description:'Stop processes and close all panels; keep files, branch and worktree', run:() => call('project.close')});
      if (project.isGit && project.currentBranch) actions.push({label:'Discard thread…', icon:'delete_outline', description:'Throw away uncommitted changes and close; keep the branch', run:() => finishThread(project.name, true), danger:true});
    }
    actions.push({label:'Close other panels', icon:'close_fullscreen', description:'Close every panel except the selected one', run:() => closeOtherPanels()});
    actions.forEach(action => { action.description ||= project ? project.branch || project.currentBranch || project.name : thread.name; });
    paletteDialog('thread-action-dialog', 'Thread actions', 'Search thread actions…', actions);
  }
  // New thread asks for its project. The current or last opened project leads the recent list and is selected, so Enter makes a thread there.
  function threadPicker() {
    const all = window.__libroProjects || [];
    const projects = all.filter(p => p.kind !== 'worktree');
    // A child thread belongs to the project of its parent workspace.
    const active = (window.__libroThreads || []).find(thread => thread.id === window.__libroActiveProject)?.project || window.__libroActiveProject;
    const current = all.find(p => (p.kind === 'worktree' ? p.name + '/' + p.branch : p.name) === active)?.name;
    const open = new Set(window.__libroPanels || []);
    const recent = projects.filter(p => p.name === current || p.baseOpened || open.has(p.name) || all.some(w => w.kind === 'worktree' && w.name === p.name && !w.closed))
      .sort((a, b) => (b.name === current) - (a.name === current));
    // Where the thread works is chosen under the search. Each Git row shows what that choice does there.
    const choice = node('div', 'ws-palette-choice'); choice.setAttribute('role', 'radiogroup'); choice.setAttribute('aria-label', 'Where the thread works');
    const [worktree] = ['Own worktree', 'Project folder'].map((label, index) => {
      // Tab in the search switches the choice, so the radios stay out of the focus order and focus stays in the search.
      const input = node('input', ''); input.type = 'radio'; input.name = 'thread-picker-place'; input.checked = !index; input.tabIndex = -1;
      const item = node('label', ''); item.append(input, node('span', '', label)); choice.append(item); return input;
    });
    const key = node('kbd', 'ws-plugin-key', 'Tab'); key.setAttribute('aria-hidden', 'true'); choice.append(key);
    const hints = [];
    const hint = () => hints.forEach(item => { item.textContent = worktree.checked ? 'New worktree from ' : 'Opens folder on '; });
    choice.addEventListener('change', hint);
    const entry = p => {
      const git = p.isGit && p.currentBranch;
      const action = node('span', 'ws-palette-hint', git ? '' : 'Opens folder · ');
      // A default branch name says little, so it shows only with the hint.
      const detail = git ? node('code', /^(main|master)$/.test(p.currentBranch) ? 'ws-palette-hint' : '', p.currentBranch) : p.isGit ? 'No branch' : 'No Git';
      if (git) hints.push(action);
      return {label:p.displayName || p.name, icon:'folder_open', description:[action, detail], run:() => {
        if (worktree.checked && git) call('thread.create', {project:p.name});
        else call('project.switch', {name:p.name});
      }};
    };
    const rest = projects.filter(p => !recent.includes(p));
    const actions = [
      {label:'General', icon:'chat_bubble_outline', description:'Chat without a folder', run:() => call('thread.create', {project:''})},
      ...(recent.length ? [{heading:'Recent'}, ...recent.map(entry)] : []),
      ...(rest.length ? [{heading:'All projects'}, ...rest.map(entry)] : []),
      {label:'Add project…', icon:'create_new_folder', description:'Open another folder', run:() => window.__libroOpenProjectDialogBrowse ? window.__libroOpenProjectDialogBrowse() : call('project.dialog.open')},
    ];
    hint();
    paletteDialog('thread-picker-dialog', 'New thread', 'Which project?', actions, {header:[choice], active:recent.length ? 1 : 0});
  }
  // A searchable list dialog. Arrows move the selection and Enter opens it; headings hide while searching.
  // Header nodes sit between the search and the list. A description is text or nodes.
  function paletteDialog(id, label, placeholder, actions, {header = [], active = 0} = {}) {
    document.getElementById(id)?.remove();
    const dialog = node('dialog', 'ws-plugin-dialog'); dialog.id = id; dialog.setAttribute('aria-label', label);
    const searchBar = node('div', 'ws-command-search');
    const search = node('input', 'ws-palette-search'); search.placeholder = placeholder; search.setAttribute('aria-label', placeholder.replace('…', '')); search.autocomplete = 'off';
    const dismiss = button('Close ' + label.toLowerCase(), 'close', () => dialog.close()); dismiss.className = 'ws-command-dismiss';
    const icon = node('i', 'material-icons-round', 'search'); icon.setAttribute('aria-hidden', 'true');
    searchBar.append(icon, search, dismiss); dialog.append(searchBar);
    // Focus stays in search, so the list is a listbox whose selected option the search names.
    const entries = node('div', 'ws-plugin-list'); entries.id = id + '-list'; entries.setAttribute('role', 'listbox'); entries.setAttribute('aria-label', label);
    search.setAttribute('role', 'combobox'); search.setAttribute('aria-controls', entries.id); search.setAttribute('aria-expanded', 'true');
    actions.forEach((action, index) => {
      if (action.heading) { const heading = node('div', 'ws-palette-heading', action.heading); heading.setAttribute('role', 'presentation'); entries.append(heading); return; }
      const entry = node('button', 'ws-plugin-entry'); entry.type = 'button'; entry.id = id + '-' + index; entry.setAttribute('role', 'option'); entry.dataset.label = action.label.toLowerCase();
      const glyph = node('i', 'material-icons-round', action.icon); glyph.setAttribute('aria-hidden', 'true');
      const copy = node('span', 'ws-plugin-copy'), description = node('small', ''); description.append(...[action.description || ''].flat());
      copy.append(node('span', '', action.label), description); entry.append(glyph, copy);
      entry.onclick = () => { dialog.close(); action.run(); }; entries.append(entry);
    });
    const empty = node('p', 'ws-palette-empty', 'No matches'); empty.hidden = true;
    // Tab steps through the header's radio choices, so the option changes without leaving the search.
    const choices = header.flatMap(item => [...item.querySelectorAll('input[type=radio]')]);
    choices.forEach(choice => choice.addEventListener('change', () => search.focus()));
    dialog.append(...header, entries, empty, node('div', 'ws-command-footer', '↑ ↓ Navigate · Enter open · Esc close'));
    const visible = () => [...entries.children].filter(entry => entry.dataset.label && !entry.hidden);
    const highlight = () => {
      visible().forEach((entry, index) => { entry.dataset.selected = String(index === active); entry.setAttribute('aria-selected', String(index === active)); });
      const selected = visible()[active];
      if (selected) search.setAttribute('aria-activedescendant', selected.id); else search.removeAttribute('aria-activedescendant');
    };
    search.oninput = () => {
      const query = search.value.trim().toLowerCase();
      [...entries.children].forEach(entry => { entry.hidden = entry.dataset.label ? !entry.dataset.label.includes(query) : !!query; });
      active = 0; empty.hidden = visible().length > 0; highlight();
    };
    search.onkeydown = event => {
      if (event.isComposing) return;
      const rows = visible();
      if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
        event.preventDefault(); active = Math.max(0, Math.min(rows.length - 1, active + (event.key === 'ArrowDown' ? 1 : -1))); highlight(); rows[active]?.scrollIntoView({block:'nearest'});
      } else if (event.key === 'Enter') { event.preventDefault(); if (!event.repeat) rows[active]?.click(); }
      else if (event.key === 'Tab' && choices.length && !event.shiftKey && !event.ctrlKey && !event.altKey && !event.metaKey) { event.preventDefault(); choices[(choices.findIndex(choice => choice.checked) + 1) % choices.length].click(); }
    };
    dialog.addEventListener('close', () => dialog.remove());
    highlight(); root.append(dialog); dialog.showModal(); search.focus();
    // DOM focus alone does not take native keyboard focus back from a browser panel.
    window.libroElectron?.focusWorkspace?.().then(() => { if (dialog.open) search.focus(); }).catch(() => {});
  }
  // A row leads with its description, up to two lines (all of them in a narrow sidebar). The last line
  // names the project and branch, then terminal, actions and status.
  function rowLabel(row, label, branch, projectName) {
    row.classList.add('ws-row-grid');
    const meta = node('small', 'ws-row-meta');
    meta.append(node('span', 'ws-row-project', projectName));
    if (branch) meta.append(node('span', 'ws-row-branch', branch));
    row.append(node('span', '', label), meta);
  }
  function threadMenu(project, trigger, point) {
    document.getElementById('thread-actions-menu')?.remove();
    const worktree = project.kind === 'worktree', thread = !project.kind;
    const menu = node('div', 'ws-browser-menu ws-thread-menu'); menu.id = 'thread-actions-menu'; menu.setAttribute('popover', 'auto'); menu.setAttribute('role', 'menu'); menu.setAttribute('aria-label', 'Thread actions');
    const add = (label, run, danger = false) => {
      const item = node('button', 'ws-thread-menu-item' + (danger ? ' ws-thread-discard' : ''), label); item.type = 'button'; item.setAttribute('role', 'menuitem');
      item.onclick = () => { menu.hidePopover(); run(); }; menu.append(item);
    };
    const actions = worktree ? threadActions(project) : thread ? agentThreadActions(project) : [
      {label:'Update description…', run:() => updateDescription(project.name, project.title || '')},
      {label:'Close thread', run:() => call('project.close', {name:project.name})},
      {label:'New thread', run:() => newThread(project.name)},
      {label:'Thread settings', run:() => projectSettings(project.name)},
      {label:'Rename project…', run:() => renameProject(project.name)},
      ...(project.isGit && project.currentBranch ? [{label:'Discard thread…', run:() => finishThread(project.name, true), danger:true}] : []),
    ];
    actions.forEach(action => add(action.label, action.run, action.danger));
    if (!worktree && !thread && (!project.isGit || !project.currentBranch)) menu.children[2].disabled = true;
    root.append(menu); menu.showPopover();
    const rect = trigger.getBoundingClientRect();
    menu.style.left = Math.max(8, Math.min(point?.x ?? rect.left, innerWidth - menu.offsetWidth - 8)) + 'px';
    menu.style.top = Math.max(8, Math.min(point?.y ?? rect.bottom, innerHeight - menu.offsetHeight - 8)) + 'px';
    menu.addEventListener('toggle', event => { if (event.newState === 'closed') { menu.remove(); if (!document.querySelector('dialog[open]')) trigger.focus(); } });
    menu.querySelector('button').focus();
  }
  // Without a project, the picker asks where the thread goes.
  function newThread(project) {
    if (project === undefined) threadPicker();
    else call('thread.create', {project});
  }
  function renderThreads() {
    const threads = window.__libroThreads || [];
    renderThreadList(document.getElementById('workspace-thread-list'), threads.filter(thread => !thread.project));
    document.querySelectorAll('[data-project-threads]').forEach(list => {
      renderThreadList(list, threads.filter(thread => thread.project === list.dataset.projectThreads && !thread.archived));
    });
  }
  function renderThreadList(list, threads) {
    if (!list) return;
    const projectLabel = thread => { const owner = (window.__libroProjects || []).find(p => p.kind === 'project' && p.name === thread.project); return owner?.displayName || thread.project || 'general'; };
    const signature = JSON.stringify([threads, window.__libroActiveProject, threads.map(projectLabel)]);
    if (list.dataset.signature === signature) return;
    list.dataset.signature = signature; list.replaceChildren();
    const appendThread = thread => {
      const item = node('div', 'ws-project-item');
      item.dataset.archived = String(thread.archived);
      const row = node('button', 'ws-project-row ws-thread-row'); row.type = 'button'; row.title = thread.name; row.dataset.projectKey = thread.id; row.dataset.kind = 'thread';
      row.setAttribute('aria-current', String(thread.id === window.__libroActiveProject));
      const icon = node('i', 'material-icons-round', 'chat_bubble_outline'); icon.setAttribute('aria-hidden', 'true');
      row.append(icon); rowLabel(row, thread.name, '', projectLabel(thread));
      row.onclick = () => {
        closeSettings();
        // A closed thread can still be active, so it switches to reopen.
        if (thread.id !== window.__libroActiveProject || thread.archived) {
          call('project.switch', {name:thread.id, focusAgent:true});
          return;
        }
        const grid = [...document.querySelectorAll('[data-workspace-project]')].find(grid => grid.dataset.workspaceProject === thread.id);
        const agent = grid && frames(grid).find(frame => frame.dataset.dock === 'center');
        if (agent && toolOverlapsFrame(grid, agent)) {
          frames(grid).filter(frame => frame.dataset.dock === 'right').forEach(frame => dockState(grid).hidden.add(frame.dataset.appId));
        }
        if (agent) select(agent.dataset.appId);
      };
      item.append(row);
      if (!thread.project) {
        const actions = button('Thread actions for ' + thread.name, 'more_horiz', event => { event.stopPropagation(); threadMenu(thread, actions); });
        actions.setAttribute('aria-haspopup', 'menu');
        actions.classList.add('ws-project-settings');
        row.oncontextmenu = event => { event.preventDefault(); threadMenu(thread, row, {x:event.clientX, y:event.clientY}); };
        item.append(actions);
      }
      list.append(item);
    };
    // Closed threads stay listed after the open ones until they are discarded.
    threads.filter(thread => !thread.archived).forEach(appendThread);
    threads.filter(thread => thread.archived).forEach(appendThread);
  }
  function renderProjects() {
    const list = document.getElementById('workspace-project-list'); if (!list) return;
    const projects = window.__libroProjects || []; const signature = JSON.stringify([projects, switching.shown, window.__libroActiveProject]);
    if (list.dataset.signature === signature) return; list.dataset.signature = signature; list.replaceChildren();
    if (leftProject !== window.__libroActiveProject) leftProject = '';
    const count = document.getElementById('workspace-project-count');
    if (count) count.textContent = String(projects.filter(project => project.kind !== 'worktree').length);
    const groups = new Map();
    projects.filter(project => project.kind !== 'worktree').forEach(project => {
      const item = node('div', 'ws-project-item'); item.dataset.kind = project.kind;
      const row = node('button', 'ws-project-row'); row.type = 'button'; row.dataset.kind = project.kind;
      row.dataset.projectKey = project.kind === 'worktree' ? project.name + '/' + project.branch : project.name;
      row.setAttribute('aria-current', String(isCurrentProject(project)));
      const projectName = project.displayName || project.name;
      row.setAttribute('aria-label', projectName);
      row.title = projectName + (project.path ? '\n' + project.path : '');
      const icon = node('i', 'material-icons-round', project.kind === 'worktree' ? 'account_tree' : 'folder_open'); icon.setAttribute('aria-hidden', 'true');
      row.append(icon, node('span', '', project.displayName || project.name));
      row.onclick = () => { closeSettings(); if (project.name === leftProject) leaveProject(''); if (project.kind === 'worktree') call('worktree.switch', {project:project.name, path:project.path, branch:project.branch}); else call('project.switch', {name:project.name}); };
      item.append(row);
      const settings = button('Settings for ' + projectName, 'settings', event => { event.stopPropagation(); projectSettings(row.dataset.projectKey); });
      settings.classList.add('ws-project-settings'); item.append(settings);
      if (project.kind !== 'worktree') {
        const create = button('New project thread', 'add', event => { event.stopPropagation(); newThread(project.name); });
        create.disabled = !project.isGit || !project.currentBranch;
        if (create.disabled) create.title = 'Project threads require a Git repository with a committed branch';
        create.classList.add('ws-project-new-thread'); item.append(create);

        const label = project.displayName || project.name;
        const remove = button('Remove ' + label + ' from Libro', 'close', event => {
          event.stopPropagation();
          const run = () => call('project.remove', {name:project.name});
          const message = 'Remove project "' + label + '" from Libro?\n\nThis only removes it from the project list. The directory and its worktrees stay on disk.';
          if (window.__libroConfirmAction) window.__libroConfirmAction('Remove project?', message, run); else run();
        });
        remove.classList.add('ws-project-remove'); item.append(remove);
      }
      const group = node('div', 'ws-project-group'); group.dataset.left = String(project.name === leftProject);
      projectDrag(row, group, project.name);
      const branches = node('div', 'ws-project-threads');
      branches.setAttribute('role', 'group');
      branches.setAttribute('aria-label', projectName + ' threads');
      group.append(item, branches); list.append(group);
      groups.set(project.name, branches);
      if (project.baseOpened) {
        const baseList = node('div', 'ws-project-item');
        const base = node('button', 'ws-project-row ws-thread-row'); base.type = 'button';
        base.dataset.kind = 'base'; base.dataset.projectKey = project.name;
        // The checkout is current only when it is open itself, not one of the project's threads.
        base.setAttribute('aria-current', String((switching.shown ?? window.__libroActiveProject) === project.name));
        const branch = project.currentBranch || projectName;
        const baseLabel = project.title || branch;
        base.title = baseLabel + (project.title ? '\n' + branch : '') + ' — ' + project.path;
        const baseIcon = node('i', 'material-icons-round', 'chat_bubble_outline'); baseIcon.setAttribute('aria-hidden', 'true');
        base.append(baseIcon); rowLabel(base, project.title || '', branch, projectName);
        base.onclick = row.onclick;
        const actions = button('Thread actions for ' + baseLabel, 'more_horiz', event => { event.stopPropagation(); threadMenu(project, actions); });
        actions.setAttribute('aria-haspopup', 'menu');
        actions.classList.add('ws-project-settings');
        base.oncontextmenu = event => { event.preventDefault(); threadMenu(project, base, {x:event.clientX, y:event.clientY}); };
        baseList.append(base, actions); branches.append(baseList);
      }
      const threadList = node('div', 'ws-project-threads');
      threadList.dataset.projectThreads = row.dataset.projectKey;
      threadList.setAttribute('role', 'group');
      threadList.setAttribute('aria-label', projectName + ' threads');
      branches.append(threadList);
    });
    projects.filter(project => project.kind === 'worktree').forEach(project => {
      const branches = groups.get(project.name);
      if (!branches) return;
      const item = node('div', 'ws-project-item');
      const row = node('button', 'ws-project-row ws-thread-row'); row.type = 'button';
      row.dataset.kind = 'worktree'; row.dataset.closed = String(!!project.closed); row.dataset.projectKey = project.name + '/' + project.branch;
      row.setAttribute('aria-current', String(isCurrentProject(project)));
      const label = project.title || project.branch;
      row.title = label + (project.title ? '\n' + project.branch : '') + ' — ' + project.path;
      const icon = node('i', 'material-icons-round', 'account_tree'); icon.setAttribute('aria-hidden', 'true');
      const parent = projects.find(item => item.kind !== 'worktree' && item.name === project.name);
      row.append(icon); rowLabel(row, project.title || '', project.branch, parent.displayName || parent.name);
      row.onclick = () => { closeSettings(); call('worktree.switch', {project:project.name, path:project.path, branch:project.branch}); };
      const settings = button('Thread actions for ' + label, 'more_horiz', event => { event.stopPropagation(); threadMenu(project, settings); });
      settings.setAttribute('aria-haspopup', 'menu');
      row.oncontextmenu = event => { event.preventDefault(); threadMenu(project, row, {x:event.clientX, y:event.clientY}); };
      settings.classList.add('ws-project-settings');
      // Threads lists worktree cards across projects in the order they were created.
      item.style.setProperty('--order', project.order || 0);
      item.append(row, settings); branches.append(item);
    });
  }
  function projectDrag(row, group, name) {
    group.dataset.projectName = name;
    // Threads orders cards on its own, so only All projects reorders projects.
    dragToReorder(row, group, true, () => root.dataset.allProjects === 'true',
      items => call('project.reorder', {names:items.map(item => item.dataset.projectName).filter(Boolean)}));
  }
  // Dragging the handle moves the item among its siblings, before or after the one it is dropped on; done gets the new order and the moved item.
  // allowed(source, target) says whether the item may move there.
  function dragToReorder(handle, item, vertical, allowed, done) {
    handle.draggable = true;
    const dragged = () => item.parentElement?.querySelector(':scope > .ws-dragging');
    const clear = () => item.parentElement?.querySelectorAll(':scope > [data-drop]').forEach(target => delete target.dataset.drop);
    const before = event => {
      const bounds = item.getBoundingClientRect();
      return vertical ? event.clientY < bounds.top + bounds.height / 2 : event.clientX < bounds.left + bounds.width / 2;
    };
    handle.ondragstart = event => {
      if (!allowed(item, item)) { event.preventDefault(); return; }
      event.dataTransfer.effectAllowed = 'move';
      event.dataTransfer.setData('text/plain', handle.getAttribute('aria-label') || '');
      item.classList.add('ws-dragging');
    };
    handle.ondragend = () => { clear(); item.classList.remove('ws-dragging'); };
    item.ondragover = event => {
      const source = dragged(); if (!source || source === item || !allowed(source, item)) return;
      event.preventDefault();
      event.dataTransfer.dropEffect = 'move';
      clear();
      item.dataset.drop = before(event) ? 'before' : 'after';
    };
    item.ondragleave = event => {
      if (!item.contains(event.relatedTarget)) delete item.dataset.drop;
    };
    item.ondrop = event => {
      const source = dragged(); if (!source || source === item || !allowed(source, item)) return;
      event.preventDefault();
      if (before(event)) item.before(source); else item.after(source);
      clear();
      done([...item.parentElement.children], source);
    };
  }
  function toolOverlapsFrame(grid, frame) {
    const tool = grid.querySelector(':scope > [data-tool-overlay=true][data-dock-visible=true]');
    if (!tool || !frame) return false;
    if (!tool.getBoundingClientRect || !frame.getBoundingClientRect) return true;
    const toolRect = tool.getBoundingClientRect();
    const frameRect = frame.getBoundingClientRect();
    // Inactive threads have no layout, so they cannot establish an overlap.
    if (!toolRect.width || !frameRect.width) return false;
    return toolRect.left < frameRect.right && toolRect.right > frameRect.left;
  }
  // Dragging thread chips saves their order. Threads lists the ordered open cards first and numbers them in that order.
  // The chips fill the places they held in the saved order, so hidden threads keep theirs.
  function reorderThreads(keys) {
    const known = key => document.querySelector('.ws-project-row[data-project-key="' + CSS.escape(key) + '"]');
    let next = 0;
    const order = (prefs.threadOrder || []).filter(known).map(key => keys.includes(key) ? keys[next++] : key);
    prefs.threadOrder = [...order, ...keys.slice(next)];
    save(); applyThreadOrder(); renderThreadShortcuts();
    // A card with a working agent can stay below the others, so the numbers stay the same; redraw the chips anyway.
    const chips = document.getElementById('workspace-thread-chips');
    if (chips) delete chips.dataset.signature;
    renderThreadChips();
  }
  function applyThreadOrder() {
    const order = prefs.threadOrder || [];
    document.querySelectorAll('.ws-project-row').forEach(row => {
      const item = row.parentElement;
      // Closed and archived cards keep their place after the open ones.
      const index = row.dataset.closed === 'true' || item.dataset.archived === 'true' ? -1 : order.indexOf(row.dataset.projectKey);
      if (index < 0) { delete item.dataset.threadOrder; item.style.removeProperty('--thread-order'); return; }
      item.dataset.threadOrder = '';
      // Working cards add 300000 and must still land after the spacer at 200000 (see .ws-thread-cards).
      item.style.setProperty('--thread-order', String(index - 99999));
    });
  }
  function renderThreadShortcuts() {
    let index = 0;
    const open = row => row.dataset.closed !== 'true' && (row.dataset.kind !== 'thread' || row.parentElement.dataset.archived !== 'true') && !(row.dataset.kind === 'base' && row.dataset.projectKey === leftProject);
    sidebarRows('.ws-project-row').forEach(row => {
      // A project with open panels and no thread rows of its own is numbered too.
      const available = row.dataset.kind === 'project'
        ? row.parentElement.dataset.panels === 'true' && ![...row.closest('.ws-project-group').querySelectorAll('.ws-thread-row')].some(open)
        : open(row);
      const number = available && index < 9 ? String(++index) : '';
      row.dataset.projectShortcut = number;
      let badge = row.querySelector('.ws-project-shortcut');
      if (!number) { badge?.remove(); row.removeAttribute('aria-keyshortcuts'); return; }
      if (!badge) { badge = node('kbd', 'ws-project-shortcut'); badge.setAttribute('aria-hidden', 'true'); row.append(badge); }
      if (row.lastElementChild !== badge) row.append(badge);
      badge.textContent = number;
      badge.title = 'Ctrl+' + number;
      row.setAttribute('aria-keyshortcuts', 'Control+' + number);
    });
  }
  // Threads shows the cards ordered by dragging chips first, then worktree cards in creation order; standalone threads follow in their own list.
  // With the setting on, cards with a working agent sit below the others (see .ws-thread-cards), so numbers follow what the user sees.
  function sidebarRows(selector) {
    const rows = [...document.querySelectorAll(selector)];
    if (root.dataset.allProjects === 'true') return rows;
    const place = row => {
      const ordered = row.parentElement.style.getPropertyValue('--thread-order');
      if (ordered) return Number(ordered);
      return row.closest('#workspace-project-list') ? Number(row.parentElement.style.getPropertyValue('--order')) || 0 : 100000;
    };
    const rank = row => place(row) + (root.dataset.moveWorking === 'true' && row.dataset.agentStatus === 'working' ? 300000 : 0);
    return rows.sort((a, b) => rank(a) - rank(b));
  }
  // Each sound gets a fresh context. A long-lived one can be missing after a
  // reload or silently dead after sleep or an audio device change.
  async function playDoneSound() {
    if (prefs.notificationSound === false) return;
    let audio;
    try { audio = new AudioContext(); } catch (_) { return; }
    // Some browsers start asynchronously or wait for a user gesture.
    if (audio.state !== 'running') await Promise.race([audio.resume(), new Promise(resolve => setTimeout(resolve, 1000))]).catch(() => {});
    if (audio.state !== 'running' || prefs.notificationSound === false) { audio.close().catch(() => {}); return; }
    const start = audio.currentTime;
    // Strummed Gmaj7 triangle chord so it stands apart from rising sine chat chimes.
    const chord = [[392.00, 0.13], [493.88, 0.11], [587.33, 0.10], [739.99, 0.085]];
    chord.forEach(([frequency, peak], index) => {
      const tone = audio.createOscillator();
      const volume = audio.createGain();
      const at = start + index * 0.035;
      tone.type = 'triangle';
      tone.frequency.value = frequency;
      volume.gain.setValueAtTime(0, at);
      volume.gain.linearRampToValueAtTime(peak, at + 0.01);
      volume.gain.exponentialRampToValueAtTime(0.001, at + 0.52);
      tone.connect(volume); volume.connect(audio.destination);
      if (index === chord.length - 1) tone.onended = () => { audio.close().catch(() => {}); };
      tone.start(at); tone.stop(at + 0.54);
    });
  }
  const backendAgentStatuses = () => Object.assign({}, ...Object.values(window.__libroWorkspaceAgents || {}));
  let previousAgentStatuses = {...window.__libroAgentStatuses};
  let previousBackendStatuses = backendAgentStatuses();
  function notifyAgentDone() {
    const statuses = window.__libroAgentStatuses || {}, backend = backendAgentStatuses();
    const finished = (current, previous, id) => current[id] === 'done' && previous[id] === 'working';
    // An agent the page shows chimes from its terminal only, so it never chimes twice.
    if (Object.keys(statuses).some(id => finished(statuses, previousAgentStatuses, id)) ||
      Object.keys(backend).some(id => finished(backend, previousBackendStatuses, id) && !document.getElementById('frame-' + id))) playDoneSound();
    previousAgentStatuses = {...statuses};
    previousBackendStatuses = backend;
  }
  window.addEventListener('libro-agent-status', notifyAgentDone);
  function saveNotificationSound(value) {
    const enabled = value === 'on';
    const status = document.getElementById('notification-sound-status');
    try {
      const updated = {...prefs, notificationSound:enabled};
      localStorage.setItem('libro.workspace', JSON.stringify(updated));
      prefs = updated;
      status.textContent = enabled ? 'Notification sound on.' : 'Notification sound off.';
      return true;
    } catch (_) {
      document.getElementById('notification-sound').value = prefs.notificationSound === false ? 'off' : 'on';
      status.textContent = 'Could not save. Please try again.';
      return false;
    }
  }
  function saveMoveWorkingThreads(value) {
    const enabled = value === 'on';
    try {
      const updated = {...prefs, moveWorkingThreads:enabled};
      localStorage.setItem('libro.workspace', JSON.stringify(updated));
      prefs = updated;
    } catch (_) {
      document.getElementById('move-working-threads').value = prefs.moveWorkingThreads === true ? 'on' : 'off';
      return false;
    }
    root.dataset.moveWorking = String(enabled);
    renderThreadShortcuts();
    return true;
  }
  function saveThreadTabs(value) {
    try {
      const updated = {...prefs, threadTabs:value === 'on'};
      localStorage.setItem('libro.workspace', JSON.stringify(updated));
      prefs = updated;
    } catch (_) {
      document.getElementById('thread-tabs').value = prefs.threadTabs === true ? 'on' : 'off';
      return false;
    }
    refresh();
    return true;
  }
  function saveAgentWidth(value) {
    try {
      const updated = {...prefs, agentWidth:Number(value)};
      localStorage.setItem('libro.workspace', JSON.stringify(updated));
      prefs = updated;
    } catch (_) {
      document.getElementById('agent-width').value = String(agentWidth());
      return false;
    }
    refresh();
    return true;
  }
  function saveVoiceTyping(value) {
    const enabled = value === 'on';
    try {
      const updated = {...prefs, voiceTyping:enabled};
      localStorage.setItem('libro.workspace', JSON.stringify(updated));
      prefs = updated;
    } catch (_) {
      document.getElementById('voice-typing').value = prefs.voiceTyping === false ? 'off' : 'on';
      return false;
    }
    if (!enabled) window.libroVoice?.cancel();
    syncWorkspaceShortcuts();
    refresh();
    return true;
  }
  function toggleProjects(show = !prefs.allProjects) {
    prefs.allProjects = show; save(); refresh();
  }
  const acknowledgedAgents = new Set();
  // The page knows the status of agents it shows from their terminals. The backend reports every agent,
  // which covers threads the page has not rendered and terminals that lost their connection.
  function agentStatuses() {
    return Object.assign({}, ...Object.values(window.__libroWorkspaceAgents || {}), window.__libroAgentStatuses);
  }
  const agentStatus = id => agentStatuses()[id];
  // The agents of a workspace: its rendered frames, otherwise the ones the backend reports.
  function workspaceAgentIDs(key, grid) {
    return grid ? frames(grid).filter(frame => frame.dataset.dock === 'center').map(frame => frame.dataset.appId) : Object.keys(window.__libroWorkspaceAgents?.[key] || {});
  }
  function acknowledgeProjectActivity(key) {
    const grid = [...document.querySelectorAll('[data-workspace-project]')].find(grid => grid.dataset.workspaceProject === key);
    let changed = false;
    workspaceAgentIDs(key, grid).forEach(id => {
      if (agentStatus(id) === 'done' && !acknowledgedAgents.has(id)) {
        acknowledgedAgents.add(id);
        changed = true;
      }
    });
    if (changed) renderProjectActivity();
  }
  function acknowledgeProjectInteraction(event) {
    const thread = event.target.closest?.('.ws-project-agent, [data-app-id]');
    const id = thread?.dataset.agentId || thread?.dataset.appId;
    if (id) {
      if (agentStatus(id) === 'done') {
        acknowledgedAgents.add(id);
        renderProjectActivity();
      }
      return;
    }
    const row = event.target.closest?.('.ws-project-row');
    const project = event.target.closest?.('.ws-project');
    const grid = project?.querySelector('[data-workspace-project]');
    const key = row?.dataset.projectKey || grid?.dataset.workspaceProject;
    if (key) acknowledgeProjectActivity(key);
    else if (event.type === 'keydown' && event.target === document.body) acknowledgeProjectActivity(window.__libroActiveProject);
  }
  ['pointerdown', 'keydown', 'input', 'wheel'].forEach(type => {
    document.addEventListener(type, acknowledgeProjectInteraction, {capture:true, passive:true});
  });
  function renderProjectActivity() {
    const statuses = agentStatuses();
    for (const id of acknowledgedAgents) {
      if (statuses[id] !== 'done') acknowledgedAgents.delete(id);
    }
    document.querySelectorAll('.ws-project-agent').forEach(tab => {
      const id = tab.dataset.agentId;
      const state = acknowledgedAgents.has(id) && statuses[id] === 'done' ? 'idle' : statuses[id];
      const status = state === 'working' ? 'Working' : state === 'done' ? 'Done' : '';
      tab.dataset.agentStatus = status ? state : '';
      tab.querySelector('i').textContent = state === 'working' ? 'sync' : state === 'done' ? 'check_circle_outline' : 'chat_bubble_outline';
      let badge = tab.querySelector('.ws-thread-status');
      if (status && !badge) {
        badge = node('small', 'ws-thread-status');
      }
      if (badge) {
        if (status) {
          badge.textContent = status;
          tab.insertBefore(badge, tab.querySelector('.ws-project-shortcut'));
        }
        else badge.remove();
      }
      tab.setAttribute('aria-label', tab.querySelector('span').textContent + (status ? ': ' + status : ''));
    });
    const projects = new Map();
    const workspaceState = ids => {
      const states = ids.map(id => acknowledgedAgents.has(id) && statuses[id] === 'done' ? 'idle' : statuses[id]);
      return states.includes('working') ? 'working' : states.includes('done') && states.every(state => state === 'done' || state === 'idle') ? 'done' : '';
    };
    document.querySelectorAll('[data-workspace-project]').forEach(grid => {
      projects.set(grid.dataset.workspaceProject, workspaceState(workspaceAgentIDs(grid.dataset.workspaceProject, grid)));
    });
    // Threads this page has not rendered, such as one made on the phone.
    for (const workspace of Object.keys(window.__libroWorkspaceAgents || {})) {
      if (!projects.has(workspace)) projects.set(workspace, workspaceState(workspaceAgentIDs(workspace)));
    }
    // Project rows keep their folder icon; their threads show agent activity.
    let moved = false;
    document.querySelectorAll('.ws-project-row:not([data-kind=project])').forEach(row => {
      const state = projects.get(row.dataset.projectKey) || '';
      if (row.dataset.agentStatus === state) return;
      moved ||= row.dataset.agentStatus === 'working' || state === 'working';
      row.dataset.agentStatus = state;
      row.querySelector('i').textContent = state === 'working' ? 'sync' : state === 'done' ? 'check_circle_outline' : row.dataset.kind === 'worktree' ? 'account_tree' : 'chat_bubble_outline';
      // A card without a description goes by its branch.
      const label = row.querySelector('span').textContent || row.querySelector('.ws-row-branch')?.textContent || '';
      row.setAttribute('aria-label', label + (state === 'working' ? ': agents working' : state === 'done' ? ': all agents done' : ''));
    });
    // A card that starts or stops working moves, so the numbers follow it.
    if (moved) renderThreadShortcuts();
  }
  window.addEventListener('libro-agent-status', renderProjectActivity);
  function renderProjectTerminals() {
    const running = new Set([...document.querySelectorAll('[data-workspace-project]')]
      .filter(grid => grid.querySelector('[data-dock="bottom"] [data-process-status="running"]'))
      .map(grid => grid.dataset.projectScope || grid.dataset.workspaceProject));
    document.querySelectorAll('.ws-project-row').forEach(row => {
      const thread = (window.__libroThreads || []).find(thread => thread.id === row.dataset.projectKey);
      const active = ['base', 'worktree', 'thread'].includes(row.dataset.kind) && !thread?.project && running.has(row.dataset.projectKey);
      let icon = row.querySelector('.ws-project-terminal');
      if (!active) { icon?.remove(); return; }
      if (icon) return;
      icon = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
      icon.classList.add('ws-project-terminal');
      icon.setAttribute('viewBox', '0 0 24 24');
      icon.setAttribute('role', 'img');
      icon.setAttribute('aria-label', 'Command running in bottom terminal');
      const title = document.createElementNS(icon.namespaceURI, 'title');
      title.textContent = 'Command running in bottom terminal';
      const path = document.createElementNS(icon.namespaceURI, 'path');
      path.setAttribute('d', 'm4 5 6 6-6 6m9 0h7');
      icon.append(title, path);
      row.insertBefore(icon, row.querySelector('.ws-project-shortcut'));
    });
  }
  window.addEventListener('libro-process-status', renderProjectTerminals);
  // Rows with open panels read as cards; the main folder uses its branch card when it has one.
  function renderProjectPanels() {
    const open = new Set(window.__libroPanels || []);
    document.querySelectorAll('.ws-project-row').forEach(row => {
      const card = row.dataset.kind === 'project' && row.closest('.ws-project-group')?.querySelector('.ws-thread-row[data-kind=base]');
      row.parentElement.dataset.panels = String(!card && open.has(row.dataset.projectKey));
    });
  }
  // The thread list button heads the sidebar and, with threads in the tab row, leads that row: wide windows switch between the
  // sidebar and threads in the tab row with it, narrow ones open the list over the panels. One chip per numbered card follows it:
  // its digit in the status color and its project, or the project and description for the open thread. A chip opens its card; the tooltip
  // names the whole thread. The tools stay in the sidebar, or in its list over the panels.
  // Opening a thread can replace the tab row that holds the list button, so it is kept and put back.
  let threadList = null;
  // Narrow windows keep the sidebar folded, so the button and the sidebar key open or close its list over the panels.
  // Wide windows switch between the sidebar and threads in the tab row.
  // A full screen panel hides the sidebar, so they leave full screen and show it.
  function toggleThreadList() {
    const full = root.hasAttribute('data-panel-full');
    if (full) maximize(maximized);
    // A tool panel at MAX covers the sidebar, so they also return that panel to its previous size.
    const cover = root.hasAttribute('data-panel-max') && maxPanel();
    if (cover) {
      select(cover.dataset.appId);
      call('app.resize.max.toggle', {maxPixel: window.__libroAppWidthMaxPixel()});
      return;
    }
    if (narrowWindow.matches) projectMenu(full || undefined); else if (!full || prefs.threadTabs === true) saveThreadTabs(!full && prefs.threadTabs !== true ? 'on' : 'off');
  }
  function renderThreadChips() {
    const folded = !!root.dataset.fold;
    if (!threadList) { threadList = button('', 'menu', toggleThreadList); threadList.dataset.threadList = ''; }
    const label = (narrowWindow.matches ? 'Threads and projects' : folded ? 'Show sidebar' : 'Threads in the tab row') + (toolKeys['sidebar'] ? ' (' + toolKeys['sidebar'] + ')' : '');
    document.querySelectorAll('[data-thread-list]').forEach(list => { list.title = label; list.setAttribute('aria-label', label); });
    threadList.title = label; threadList.setAttribute('aria-label', label);
    const tabs = activeGrid()?.parentElement.querySelector('.ws-tool-tabs');
    let chips = document.getElementById('workspace-thread-chips');
    if (!folded || !tabs) { chips?.remove(); if (tabs) tabs.hidden = !tabs.childElementCount; return; }
    if (!chips) { chips = node('div', 'ws-thread-chips'); chips.id = 'workspace-thread-chips'; chips.setAttribute('role', 'group'); chips.setAttribute('aria-label', 'Threads'); }
    if (tabs.firstElementChild !== chips) tabs.prepend(chips);
    tabs.hidden = false;
    const rows = [...document.querySelectorAll('.ws-project-row[data-project-shortcut]:not([data-project-shortcut=""])')].sort((a, b) => a.dataset.projectShortcut - b.dataset.projectShortcut);
    // The open thread has a chip even without a number, after the numbered ones.
    const openRow = document.querySelector('.ws-thread-row[aria-current=true]');
    if (openRow && !rows.includes(openRow)) rows.push(openRow);
    const text = (row, selector) => row.querySelector(selector)?.textContent || '';
    const items = rows.map(row => [row.dataset.projectShortcut || '', row.dataset.projectKey, row.dataset.agentStatus || '', row.getAttribute('aria-current') === 'true', text(row, ':scope > span'), text(row, '.ws-row-project'), text(row, '.ws-row-branch'), !!row.querySelector('.ws-project-terminal')]);
    const signature = JSON.stringify(items);
    if (chips.dataset.signature === signature && chips.firstElementChild === threadList) return;
    // Redrawing during a drag would drop the dragged chip; its drop or end redraws.
    if (chips.querySelector(':scope > .ws-dragging')) return;
    // Redrawing keeps keyboard focus on the list button or the same thread's chip.
    const focused = chips.contains(document.activeElement) ? document.activeElement.dataset.projectKey : null;
    let focusTarget = document.activeElement === threadList ? threadList : null;
    chips.dataset.signature = signature;
    chips.replaceChildren(threadList);
    items.forEach(([number, key, status, current, label, project, branch, terminal], i) => {
      const chip = node('button', 'ws-thread-chip'); chip.type = 'button'; chip.dataset.projectKey = key;
      // The open thread shows its description, or a checkout its branch, after its project, so the row shows where the panels belong.
      const detail = current && (label || branch);
      const shown = detail || project || label;
      const named = detail && project && detail !== project;
      chip.append(node('b', '', number));
      if (named) chip.append(node('span', 'ws-thread-chip-project', project));
      chip.append(node('span', '', shown));
      // A working or done agent shows the same icon as its sidebar card, and so does a command running in its bottom terminal.
      // The icons are hidden from screen readers; the chip's name says the same in words.
      if (status) { const icon = node('i', 'material-icons-round', status === 'working' ? 'sync' : 'check_circle_outline'); icon.setAttribute('aria-hidden', 'true'); chip.append(icon); }
      if (terminal) { const icon = rows[i].querySelector('.ws-project-terminal').cloneNode(true); icon.setAttribute('aria-hidden', 'true'); chip.append(icon); }
      chip.setAttribute('aria-label', [(number + ' ' + (named ? project + ', ' : '') + shown).trim(), status === 'working' ? 'agents working' : status === 'done' ? 'all agents done' : '', terminal ? 'command running in bottom terminal' : ''].filter(Boolean).join(', '));
      chip.title = [label, [project, branch].filter(Boolean).join(' / ')].filter(Boolean).join('\n') + (number ? ' (Ctrl+' + number + ')' : '');
      chip.setAttribute('aria-current', String(current));
      if (status) chip.dataset.agentStatus = status;
      // The sidebar may have redrawn its row since, so the click finds the current one.
      const kind = rows[i].dataset.kind;
      chip.onclick = () => (document.querySelector('.ws-project-row[data-kind="' + CSS.escape(kind) + '"][data-project-key="' + CSS.escape(key) + '"]') || rows[i]).click(); chips.append(chip);
      // All projects keeps cards in their projects, and moved working threads stay below the others.
      const working = item => root.dataset.moveWorking === 'true' && item.dataset.agentStatus === 'working';
      dragToReorder(chip, chip, false, (source, target) => root.dataset.allProjects !== 'true' && working(source) === working(target),
        // Only the moved chip's group is saved, so a working thread shown last keeps its saved place.
        (items, source) => reorderThreads(items.filter(item => working(item) === working(source)).map(item => item.dataset.projectKey).filter(Boolean)));
      chip.addEventListener('dragend', () => requestAnimationFrame(renderThreadChips));
      if (key === focused) focusTarget = chip;
    });
    // Let the browser scroll to the focused button after the row has its final layout.
    focusTarget?.focus();
    // A thread opened from the sidebar or by its key stays visible in a narrow row.
    chips.querySelector('.ws-thread-chip[aria-current=true]')?.scrollIntoView({block:'nearest', inline:'nearest'});
  }
  new MutationObserver(() => requestAnimationFrame(renderThreadChips)).observe(root.querySelector('.ws-navigation'), {childList:true, subtree:true, attributes:true, attributeFilter:['data-project-shortcut', 'data-agent-status', 'aria-current']});
  let queued = false;
  // Terminal output changes the page constantly but never a panel, so it is skipped first.
  const observer = new MutationObserver(records => {
    if (records.some(record => !record.target.closest?.('[data-terminal], #libro-action-effects') && ((record.type === 'attributes' && record.target.matches('[data-app-id]')) || [...record.addedNodes, ...record.removedNodes].some(n => n.nodeType === 1 && (n.matches('[data-app-id], [data-workspace-project], .ws-project, #top-bar') || n.querySelector('[data-app-id], [data-workspace-project]')))))) schedule();
  });
  function schedule() { if (!queued) { queued = true; requestAnimationFrame(() => { queued = false; refresh(); }); } }
  // Replacing a project's DOM can reset its hidden styles. Always reconcile
  // visibility with server state so inactive welcome screens cannot reappear.
  function syncProjectVisibility() {
    if (typeof window.__libroActiveProject !== 'string') return;
    document.querySelectorAll('[data-workspace-project]').forEach(grid => {
      const active = grid.dataset.workspaceProject === window.__libroActiveProject;
      const project = grid.parentElement;
      project.style.display = active ? 'flex' : 'none';
      project.style.visibility = active ? 'visible' : 'hidden';
      project.style.pointerEvents = active ? '' : 'none';
      project.style.position = active ? '' : 'absolute';
      project.style.inset = active ? '' : '0';
      project.style.zIndex = active ? '' : '0';
      if (active) project.removeAttribute('aria-hidden');
      else project.setAttribute('aria-hidden', 'true');
    });
  }
  function refresh() {
    observer.disconnect();
    if (switching.shown !== null) window.__libroActiveProject = switching.shown;
    syncProjectVisibility();
    const sidebar = document.getElementById('workspace-projects');
    if (sidebar) resizeHandle(sidebar, 'sidebar');
    if (Number.isFinite(prefs.sidebarWidth)) root.style.setProperty('--ws-projects', Math.max(140, Math.min(prefs.sidebarWidth, 480, innerWidth - 48)) + 'px');
    root.dataset.thread = String(isThread());
    // Only open threads show until All projects lists every project with its closed and archived threads.
    root.dataset.allProjects = String(!!prefs.allProjects);
    document.getElementById('workspace-all-projects')?.setAttribute('aria-expanded', String(!!prefs.allProjects));
    root.dataset.voiceTyping = String(prefs.voiceTyping !== false);
    root.dataset.moveWorking = String(prefs.moveWorkingThreads === true);
    foldState();
    renderProjects();
    renderThreads();
    renderProjectActivity();
    renderProjectTerminals();
    renderProjectPanels();
    applyThreadOrder();
    // Project numbers depend on the panel state and order set above.
    renderThreadShortcuts();
    window.libroFiles?.init();
    window.libroRepos?.init();
    // A full screen panel also hides the sidebar, rail and tabs; set it before docks measure the grid.
    const fullGrid = activeGrid();
    root.toggleAttribute('data-panel-full', !!fullGrid && frames(fullGrid).some(frame => frame.dataset.appId === maximized));
    document.querySelectorAll('[data-workspace-project]').forEach(grid => {
      const all = frames(grid);
      const full = all.find(frame => frame.dataset.appId === maximized);
      grid.dataset.maximized = full ? full.dataset.appId : '';
      all.forEach(frame => {
        frame.dataset.maximized = String(frame === full);
        frame.dataset.selected = String(frame.dataset.appId === window.__libroSelectedApp);
        frame.setAttribute('role', 'region');
        frame.setAttribute('aria-label', frame.dataset.appName || 'Terminal');
      });
      layoutDocks(grid, all, full);
    });
    // Up to Full HD, a tool panel at MAX also covers the sidebar and rail, so it uses the whole window width.
    // Hiding them resizes the main area, whose observer lays the docks out again at the new width.
    // Focus left in the hidden rail, such as on its size picker, moves to the panel so shortcuts keep working.
    // Focusing scrolls the panel, which refreshes again, so it waits for the next frame.
    const cover = fullHDWindow.matches && maxPanel();
    root.toggleAttribute('data-panel-max', !!cover);
    if (cover && document.activeElement?.closest('.ws-sidebar, .ws-tool-rail')) requestAnimationFrame(() => window.__libroFocusAppByID?.(cover.dataset.appId));
    observer.observe(document.getElementById('main-area'), {childList:true, subtree:true, attributes:true, attributeFilter:['style', 'data-dock', 'data-task-title', 'data-app-name']});
  }
  function restorePanelFocus() {
    const grid = activeGrid();
    if (!grid) return;
    refresh();
    const visible = frames(grid).filter(frame => frame.dataset.dockVisible === 'true');
    const frame = visible.find(frame => frame.dataset.appId === window.__libroSelectedApp) ||
      visible.find(frame => frame.dataset.appId === dockState(grid).agent) || visible[0];
    if (frame) select(frame.dataset.appId);
    else window.__libroSelectedApp = '';
  }
  function currentAgent(grid) {
    const agents = frames(grid).filter(frame => frame.dataset.dock === 'center');
    return agents.find(frame => frame.dataset.appId === dockState(grid).agent) || agents[0];
  }
  function restoreAgentFocus(grid) {
    const agent = currentAgent(grid);
    if (agent) select(agent.dataset.appId); else refresh();
  }
  function tool(id) {
    const grid = activeGrid(); if (!grid) return;
    const state = dockState(grid);
    const matches = frames(grid).filter(frame => frame.dataset.dock === 'right' && frame.dataset.plugin === id);
    const existing = matches.find(frame => frame.dataset.appId === window.__libroSelectedApp) ||
      matches.find(frame => frame.dataset.appId === state.right) || matches[0];
    if (existing) select(existing.dataset.appId); else openPlugin(id, 'right');
  }
  function newBrowser() { openPlugin('browser', 'right'); }
  function newTerminal() { openPlugin('terminal', 'right'); }
  function navigateBrowser(delta) {
    const grid = activeGrid(); if (!grid) return;
    const all = frames(grid);
    // A selected side terminal cycles terminals; anything else cycles browsers.
    const terminals = sideTerminal(all.find(frame => frame.dataset.appId === window.__libroSelectedApp));
    const panels = all.filter(frame => terminals ? sideTerminal(frame) : frame.dataset.appType === 'url' && !['files', 'repos'].includes(frame.dataset.plugin));
    if (!panels.length) return;
    const selected = panels.findIndex(frame => frame.dataset.appId === window.__libroSelectedApp);
    const state = dockState(grid);
    const current = selected >= 0 ? selected : panels.findIndex(frame => frame.dataset.appId === (state.browser || state.right));
    select(step(panels, current, delta).dataset.appId);
  }
  // Step through a panel list, stopping at its first and last panel.
  function step(list, current, delta) { return list[current < 0 ? (delta > 0 ? 0 : list.length - 1) : Math.max(0, Math.min(current + delta, list.length - 1))]; }
  function sideTerminal(frame) { return frame?.dataset.dock === 'right' && frame.dataset.plugin === 'terminal'; }
  function newAgentPanel() { launcher('center', undefined, false, true); }
  // Agent panels share one column; switching shows another agent in it.
  function navigateAgent(delta) {
    const grid = activeGrid(); if (!grid) return false;
    const all = frames(grid);
    const agents = all.filter(frame => frame.dataset.dock === 'center');
    if (agents.length < 2) return false;
    const selected = all.find(frame => frame.dataset.appId === window.__libroSelectedApp);
    if (selected?.dataset.appType === 'url' && !['files', 'repos'].includes(selected.dataset.plugin) || sideTerminal(selected)) return false;
    const state = dockState(grid);
    const current = Math.max(0, agents.findIndex(frame => frame.dataset.appId === state.agent));
    // Like a tab click, show the agent instead of leaving a tool over it.
    if (grid.querySelector('[data-tool-overlay=true][data-dock-visible=true]')) {
      all.filter(frame => frame.dataset.dock === 'right').forEach(frame => state.hidden.add(frame.dataset.appId));
    }
    select(step(agents, current, delta).dataset.appId);
    return true;
  }
  let toolKeys = window.__libroToolKeys || {};
  function syncWorkspaceShortcuts() {
    window.libroElectron?.setWorkspaceShortcuts?.(Object.entries(toolKeys).filter(([id]) => id !== 'voice' || prefs.voiceTyping !== false).map(([, key]) => key));
  }
  syncWorkspaceShortcuts();
  function shortcut(event) {
    if (event.key === 'CapsLock' && !event.ctrlKey && !event.altKey && !event.metaKey && !event.shiftKey) return 'CapsLock';
    const key = event.key === '+' ? '=' : event.key;
    if (!/^([a-z0-9=,.;\[\]\-]|Enter)$/i.test(key) || !(event.ctrlKey || event.altKey || event.metaKey)) return '';
    return (event.ctrlKey ? 'Ctrl+' : '') + (event.altKey ? 'Alt+' : '') + (event.shiftKey && event.key !== '+' ? 'Shift+' : '') + (event.metaKey ? 'Meta+' : '') + (key === 'Enter' ? key : key.toUpperCase());
  }
  function zoom(action) {
    const method = {'zoom-in':'zoomIn', 'zoom-out':'zoomOut', 'zoom-reset':'zoomReset'}[action];
    if (!method) return;
    if (window.libroElectron?.[method]) { window.libroElectron[method](); return; }
    const current = Number(document.documentElement.style.zoom) || 1;
    document.documentElement.style.zoom = action === 'zoom-reset' ? 1 : Math.max(0.5, Math.min(2, current + (action === 'zoom-in' ? 0.1 : -0.1)));
    window.dispatchEvent(new Event('resize'));
  }
  function fillToolKeys(bindings) {
    const customRows = document.getElementById('tool-key-custom-rows');
    if (customRows) {
      customRows.replaceChildren();
      window.__libroPlugins.filter(p => p.dock === 'right' && ['terminal', 'url'].includes(p.type) && !['terminal', 'browser', 'files', 'repos', 'nvim', 'lazyrepo', 'lazydata'].includes(p.id) && !p.removed).forEach(plugin => {
        const row = node('div', 'ws-settings-row ws-agent-command-row');
        const label = node('label', '', plugin.name);
        const input = node('input', 'ws-agent-command');
        input.id = 'tool-key-' + plugin.id; label.htmlFor = input.id;
        input.dataset.toolKey = plugin.id; input.readOnly = true; input.placeholder = 'Press shortcut';
        row.append(label, input, button('Clear ' + plugin.name + ' shortcut', 'close', () => { setShortcutValue(input, ''); input.focus(); }));
        customRows.append(row);
      });
    }
    document.querySelectorAll('[data-tool-key]').forEach(input => input.value = bindings[input.dataset.toolKey] || '');
  }
  function updateToolHints() {
    syncWorkspaceShortcuts();
    window.libroVoice?.refresh();
    document.querySelectorAll('.ws-new-thread-key').forEach(key => key.textContent = toolKeys['new-thread'] || '');
    document.querySelectorAll('.ws-tool-rail button, .ws-sidebar button:is(.ws-button, .ws-new-thread)').forEach(button => {
      const name = button.getAttribute('aria-label');
      if (name === 'New thread') button.title = name + (toolKeys['new-thread'] ? ' (' + toolKeys['new-thread'] + ')' : '');
    });
  }
  function saveToolKeys() {
    const bindings = {...toolKeys};
    document.querySelectorAll('#tool-key-form [data-tool-key]').forEach(input => bindings[input.dataset.toolKey] = input.value);
    document.querySelectorAll('#tool-key-form [type=submit]').forEach(button => button.disabled = true);
    document.querySelectorAll('#tool-key-status, [data-tool-key-status]').forEach(status => status.textContent = 'Saving…');
    call('settings.tool-keys', {bindings});
  }
  function setShortcutValue(input, value) {
    document.querySelectorAll('[data-tool-key]').forEach(field => {
      if (field.dataset.toolKey === input.dataset.toolKey) field.value = value;
    });
  }
  document.addEventListener('input', event => {
    if (event.target.matches('[data-tool-key]')) setShortcutValue(event.target, event.target.value);
  });
  function resetToolKeys() { document.querySelectorAll('#tool-key-form [data-tool-key]').forEach(input => setShortcutValue(input, window.__libroDefaultToolKeys[input.dataset.toolKey] || '')); }
  function toolKeysSaved(bindings, message) {
    document.querySelectorAll('#tool-key-form [type=submit]').forEach(button => button.disabled = false);
    document.querySelectorAll('#tool-key-status, [data-tool-key-status]').forEach(status => status.textContent = message);
    if (bindings) { toolKeys = bindings; fillToolKeys(bindings); updateToolHints(); }
  }
  let lastCtrlA = 0;
  let lastCtrlAGrid;
  let lastCtrlNumber = '';
  let lastCtrlNumberAt = 0;
  function closeOtherPanels() {
    call('app.close.others', {id:window.__libroSelectedApp || ''});
  }
  window.addEventListener('keydown', event => {
    const input = event.target.closest?.('[data-tool-key]');
    if (input) {
      if (event.key === 'Tab') return;
      event.preventDefault(); event.stopImmediatePropagation();
      if (event.key === 'Backspace' || event.key === 'Delete') setShortcutValue(input, '');
      else if (shortcut(event)) setShortcutValue(input, shortcut(event));
      return;
    }
    // Keys replayed from a file preview come from a page that may be untrusted.
    if (event.libroPreview) return;
    // Let the Files editor receive its Vim scroll keys before global tool shortcuts.
    if (event.ctrlKey && !event.altKey && !event.metaKey && !event.shiftKey &&
        ['d', 'u'].includes(event.key.toLowerCase()) &&
        event.target.closest?.('[data-files] .cm-content')) return;
    if(event.ctrlKey && !event.altKey && !event.metaKey && !event.shiftKey && ['n','p','e','d','u'].includes(event.key.toLowerCase()) && event.target.closest?.('[data-files] .ws-file-navigation .ws-file-results, [data-files] .ws-file-symbol-dialog')) return;
    const binding = shortcut(event);
    const zoomAction = binding && ['zoom-in', 'zoom-out', 'zoom-reset'].find(id => toolKeys[id] === binding);
    if (zoomAction) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) zoom(zoomAction);
      return;
    }
    if (binding && binding === toolKeys['settings']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat && (!document.getElementById('workspace-settings').hidden || !document.querySelector('dialog[open], #libro-confirm-popover'))) settings();
      return;
    }
    if (binding && binding === toolKeys.voice) {
      // Disabled voice typing leaves the key to the focused page.
      if (prefs.voiceTyping === false) return;
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) void window.libroVoice?.toggle();
      return;
    }
    if (!document.getElementById('workspace-settings').hidden || document.querySelector('dialog[open], #libro-confirm-popover')) { lastCtrlA = 0; return; }
    // A held Ctrl+A goes on to the Ctrl+A handler below, which keeps it from the focused page (Vim's Ctrl+A changes a number).
    if (event.ctrlKey && !event.metaKey && !event.altKey && !event.shiftKey && event.key.toLowerCase() === 'a') {
      if (!event.repeat) {
        const now = performance.now();
        const grid = activeGrid();
        const popup = [...document.querySelectorAll('[aria-modal="true"]')].some(modal => modal.getClientRects().length);
        if (grid && !popup && grid === lastCtrlAGrid && lastCtrlA && now - lastCtrlA < 450) {
          // A quick second press picks another agent for the current panel.
          lastCtrlA = 0; event.preventDefault(); event.stopImmediatePropagation();
          if (currentAgent(grid)) launcher('center', undefined, true);
          return;
        }
        lastCtrlA = now; lastCtrlAGrid = grid;
      }
    } else if (!['Control', 'Shift', 'Alt', 'Meta'].includes(event.key)) lastCtrlA = 0;
    const number = /^[1-9]$/.test(event.key) ? event.key : /^Digit[1-9]$/.test(event.code || '') ? event.code.slice(-1) : '';
    if (event.ctrlKey && !event.metaKey && !event.altKey && !event.shiftKey && number) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) {
        renderThreadShortcuts();
        const row = document.querySelector('[data-project-shortcut="' + number + '"]');
        // A quick second press opens the project that owns the numbered thread.
        const now = performance.now();
        const twice = number === lastCtrlNumber && now - lastCtrlNumberAt < 450;
        lastCtrlNumber = twice ? '' : number; lastCtrlNumberAt = now;
        (twice ? row?.closest('.ws-project-group')?.querySelector('.ws-project-row[data-kind=project]') : row)?.click();
      }
      return;
    }
    // Digits 1-3 start the quick agents on an empty project page.
    // Match the typed character, so Shift+1 (!) or an unshifted Czech top row does not launch.
    if (!event.ctrlKey && !event.metaKey && !event.altKey && /^[1-3]$/.test(event.key) &&
        !event.target.closest?.('input:not([type="checkbox"]), textarea, select, [contenteditable]:not([contenteditable="false"])') &&
        ![...document.querySelectorAll('[aria-modal="true"]')].some(modal => modal.getClientRects().length)) {
      const launch = activeGrid()?.querySelector(':scope > .ws-empty[data-zone="center"] [data-agent-shortcut="' + event.key + '"]');
      if (launch) {
        event.preventDefault(); event.stopImmediatePropagation();
        if (!event.repeat) launch.click();
        return;
      }
    }
    if (binding && (binding === toolKeys['panel-size-down'] || binding === toolKeys['panel-size-up'])) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) window.__libroResizeSelectedAppStep(binding === toolKeys['panel-size-down'] ? -1 : 1, sid);
      return;
    }
    if (binding && binding === toolKeys['panel-size-max']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat && window.__libroSelectedApp) call('app.resize.max.toggle', {maxPixel: window.__libroAppWidthMaxPixel()});
      return;
    }
    if (binding && binding === toolKeys['panel-full']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat && window.__libroSelectedApp) maximize(window.__libroSelectedApp);
      return;
    }
    if (binding && binding === toolKeys['sidebar']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) toggleThreadList();
      return;
    }
    if (binding && binding === toolKeys['command-palette']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) window.__libroOpenCommandPalette?.();
      return;
    }
    if (binding && (binding === toolKeys['previous-agent'] || binding === toolKeys['next-agent'])) {
      const grid = activeGrid();
      const all = grid ? frames(grid) : [];
      const panels = [
        ...all.filter(frame => frame.dataset.dock === 'center'),
        ...all.filter(frame => frame.dataset.dock === 'right' && frame.dataset.dockVisible === 'true')
      ];
      if (panels.length < 2) return;
      event.preventDefault(); event.stopImmediatePropagation();
      if (event.repeat) return;
      const state = dockState(grid);
      const selected = panels.findIndex(frame => frame.dataset.appId === window.__libroSelectedApp);
      const current = selected >= 0 ? selected : Math.max(0, panels.findIndex(frame => frame.dataset.appId === state.agent));
      const step = binding === toolKeys['previous-agent'] ? -1 : 1;
      const target = panels[Math.max(0, Math.min(current + step, panels.length - 1))];
      // Leaving an overlay tool hides it so the panel underneath shows.
      if (target.dataset.toolOverlay !== 'true' && grid.querySelector('[data-tool-overlay=true][data-dock-visible=true]')) {
        frames(grid).filter(frame => frame.dataset.dock === 'right').forEach(frame => state.hidden.add(frame.dataset.appId));
      }
      select(target.dataset.appId);
      return;
    }
    if (binding && binding === toolKeys['new-browser']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) newBrowser();
      return;
    }
    if (binding && binding === toolKeys['new-terminal']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) newTerminal();
      return;
    }
    if (binding && (binding === toolKeys['previous-browser'] || binding === toolKeys['next-browser'])) {
      event.preventDefault(); event.stopImmediatePropagation();
      const delta = binding === toolKeys['previous-browser'] ? -1 : 1;
      if (!event.repeat && !navigateAgent(delta)) navigateBrowser(delta);
      return;
    }
    if (binding && binding === toolKeys['thread-actions']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) threadActionPalette();
      return;
    }
    if (binding && binding === toolKeys['finish-thread']) {
      event.preventDefault(); event.stopPropagation();
      if (!event.repeat) finishThread();
      return;
    }
    if (binding && binding === toolKeys['discard-thread']) {
      event.preventDefault(); event.stopPropagation();
      if (!event.repeat) discardThread();
      return;
    }
    if (binding && binding === toolKeys['new-thread']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) newThread();
      return;
    }
    if (binding && binding === toolKeys['agent-prompts']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat && !window.libroPrompts?.open(window.__libroActiveAgentID)) window.__libroShowToast?.('No prompts in this agent yet', '', 'info');
      return;
    }
    if (binding && binding === toolKeys['agent-task']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) window.libroWorkspace.task(window.__libroActiveAgentID || '', true);
      return;
    }
    if (binding && binding === toolKeys['replace-agent']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) launcher('center', undefined, true);
      return;
    }
    if (binding && binding === toolKeys['new-agent']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) launcher('center');
      return;
    }
    if (binding && binding === toolKeys['new-agent-panel']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) newAgentPanel();
      return;
    }
    if (binding && binding === toolKeys['project-picker']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) {
        if (window.__libroOpenProjectDialogSearch) window.__libroOpenProjectDialogSearch();
        else call('project.dialog.open');
      }
      return;
    }
    if (binding && (binding === toolKeys['run-project'] || binding === toolKeys['stop-project'])) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) call(binding === toolKeys['run-project'] ? 'project.command.run' : 'project.command.stop');
      return;
    }
    if (binding && binding === toolKeys['close-project']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (!event.repeat) {
        const grid = activeGrid();
        if (!grid) return;
        call('project.close.check');
      }
      return;
    }
    if (binding && binding === toolKeys['close-panel']) {
      event.preventDefault(); event.stopImmediatePropagation();
      if (event.repeat) return;
      const grid = activeGrid();
      const frame = grid && frames(grid).find(frame => frame.dataset.appId === window.__libroSelectedApp && frame.dataset.dockVisible === 'true');
      if (frame) { call('app.close', {id:frame.dataset.appId}); return; }
      const id = grid?.dataset.workspaceProject;
      const worktree = id && (window.__libroProjects || []).find(p => p.kind === 'worktree' && p.name + '/' + p.branch === id);
      const thread = id && (window.__libroThreads || []).find(thread => thread.id === id && !thread.project);
      if (worktree) confirmThreadQuit({name:id, source:worktree.branch, note:'Close keeps its files, branch and worktree. Discard shows what will be deleted first.', discardLabel:'Discard thread…', discard:() => finishThread(id, true)});
      else if (thread) confirmThreadQuit({name:id, source:thread.name, note:'Close keeps it in the list. Discard removes it for good.', discardLabel:'Discard thread', discard:() => call('thread.discard', {id})});
      return;
    }
    if (binding === 'Ctrl+A') {
      const grid = activeGrid();
      const agents = grid && frames(grid).filter(frame => frame.dataset.dock === 'center');
      if (!grid) return;
      event.preventDefault(); event.stopImmediatePropagation();
      if (event.repeat) return;
      if (!agents.length) { launcher('center'); return; }
      const state = dockState(grid);
      if (grid.querySelector('[data-tool-overlay=true][data-dock-visible=true]')) {
        frames(grid).filter(frame => frame.dataset.dock === 'right').forEach(frame => state.hidden.add(frame.dataset.appId));
      }
      select(currentAgent(grid).dataset.appId);
      return;
    }
    if (binding === 'Ctrl+D' && event.target.closest?.('[data-terminal]')) return;
    const id = binding && Object.keys(toolKeys).find(id => toolKeys[id] === binding);
    if (!id) return;
    event.preventDefault(); event.stopImmediatePropagation();
    if (!event.repeat) tool(id);
  }, true);
  window.addEventListener('keydown', event => {
    if (!event.ctrlKey || event.metaKey || event.altKey || event.shiftKey ||
        (event.code !== 'Backquote' && event.key !== '`')) return;
    if (event.libroPreview) return;
    event.preventDefault();
    event.stopImmediatePropagation();
    if (!event.repeat) bottom();
  }, true);
  function terminalExited(id) {
    const frame = document.getElementById('frame-' + id);
    if (!frame || frame.dataset.dock !== 'bottom') return;
    const state = dockState(frame.parentElement);
    if (state.bottomID === id || !state.bottomID) state.bottom = false;
    call('app.close', {id});
    refresh();
  }
  let restartGrid, restartSelected;
  function beginProjectRestart() {
    restartGrid = activeGrid();
    restartSelected = window.__libroSelectedApp;
    keepBottomHidden = !!restartGrid && !dockState(restartGrid).bottom;
  }
  function endProjectRestart() {
    if (keepBottomHidden) {
      dockState(restartGrid).bottom = false;
      window.__libroSelectedApp = document.getElementById('frame-' + restartSelected) ? restartSelected : '';
    }
    refresh();
    keepBottomHidden = false;
  }
  function restartProject(update) {
    beginProjectRestart();
    try { update(); } finally { endProjectRestart(); }
  }
  function bottom() {
    const grid = activeGrid(); if (!grid) return;
    const state = dockState(grid);
    const terminals = frames(grid).filter(frame => frame.dataset.dock === 'bottom');
    const terminal = terminals.find(frame => frame.dataset.appId === state.bottomID) || terminals[0];
    if (!terminal) { openPlugin('terminal', 'bottom'); return; }
    state.bottom = !state.bottom || terminal.dataset.appId !== window.__libroSelectedApp;
    if (state.bottom) select(terminal.dataset.appId); else restoreAgentFocus(grid);
  }
  function resizeHandle(host, kind) {
    if (host.querySelector(':scope > .ws-resizer')) return;
    const handle = node('div', 'ws-resizer ws-resizer-' + kind);
    const sidebar = kind === 'sidebar';
    const tools = kind === 'tools';
    const horizontal = sidebar || tools;
    handle.tabIndex = 0;
    handle.setAttribute('role', 'separator');
    handle.setAttribute('aria-label', sidebar ? 'Resize sidebar' : tools ? 'Resize tools' : 'Resize terminal');
    handle.setAttribute('aria-orientation', horizontal ? 'vertical' : 'horizontal');
    function size() { return horizontal ? host.offsetWidth : host.offsetHeight; }
    function apply(value) {
      if (sidebar) {
        prefs.sidebarWidth = Math.round(Math.max(140, Math.min(value, Math.min(480, innerWidth - 48))));
        root.style.setProperty('--ws-projects', prefs.sidebarWidth + 'px');
      } else if (tools) {
        // Beside the agent, a tool cannot grow into the agent's fixed width.
        const grid = host.parentElement;
        const agents = host.dataset.toolOverlay === 'true' ? 0 : grid.querySelectorAll(':scope > [data-dock=center][data-dock-visible=true]').length;
        const width = Math.round(Math.max(320, Math.min(value, grid.clientWidth - agents * agentWidth(), window.__libroAppWidthMaxPixel() || 2560)));
        host.style.width = width + 'px';
        host.style.flex = '0 0 ' + width + 'px';
      } else {
        prefs.terminalHeight = Math.round(Math.max(80, Math.min(value, host.parentElement.clientHeight - 120)));
      }
      handle.setAttribute('aria-valuenow', String(tools ? parseFloat(host.style.width) : sidebar ? prefs.sidebarWidth : prefs.terminalHeight));
      schedule();
    }
    function commit() {
      if (tools) window.__libroResizeApp(host.dataset.appId, host.style.width, sid);
      else save();
    }
    handle.onpointerdown = event => {
      if (event.button !== 0) return;
      event.preventDefault();
      event.stopPropagation();
      const start = horizontal ? event.clientX : event.clientY;
      const initial = size();
      const shield = node('div', 'ws-resize-shield');
      shield.style.cursor = horizontal ? 'col-resize' : 'row-resize';
      document.body.append(shield);
      handle.setPointerCapture(event.pointerId);
      handle.onpointermove = move => apply(initial + (sidebar || tools && host.dataset.toolBeside === 'true' ? move.clientX - start : tools ? start - move.clientX : start - move.clientY));
      const finish = () => {
        shield.remove();
        handle.onpointermove = null;
        handle.onpointerup = null;
        handle.onpointercancel = null;
        handle.onlostpointercapture = null;
        commit();
      };
      handle.onpointerup = handle.onpointercancel = handle.onlostpointercapture = finish;
    };
    handle.onkeydown = event => {
      const delta = sidebar || tools && host.dataset.toolBeside === 'true' ? {ArrowLeft:-16, ArrowRight:16}[event.key] : tools ? {ArrowLeft:16, ArrowRight:-16}[event.key] : {ArrowDown:-16, ArrowUp:16}[event.key];
      if (!delta) return;
      event.preventDefault();
      apply(size() + delta);
      commit();
    };
    host.append(handle);
  }
  function layoutDocks(grid, all, full) {
    const state = dockState(grid);
    const selected = all.find(frame => frame.dataset.appId === window.__libroSelectedApp);
    // Server-created panels must become visible before terminal hydration.
    all.forEach(frame => {
      if (!frame.dataset.dockSeen) {
        frame.dataset.dockSeen = 'true';
        if (frame.dataset.dock === 'bottom' && !keepBottomHidden) state.bottom = true;
        if (frame.dataset.dock === 'right') state.right = frame.dataset.appId;
      }
    });
    if (selected && grid.dataset.lastSelected !== selected.dataset.appId) {
        state.hidden.delete(selected.dataset.appId);
        if (selected.dataset.dock === 'right') state.right = selected.dataset.appId;
        // Restoring selection on a project switch must preserve bottom visibility.
        // Explicit selection opens the terminal in select().
    }
    if (selected?.dataset.appType === 'url' && !['files', 'repos'].includes(selected.dataset.plugin)) state.browser = selected.dataset.appId;
    if (selected?.dataset.dock === 'center') state.agent = selected.dataset.appId;
    grid.dataset.lastSelected = selected?.dataset.appId || '';
    // Preset sizes larger than the window shrink to fit instead of scrolling.
    const width = frame => Math.min(grid.clientWidth, frame.style.width.endsWith('%') ? grid.clientWidth : parseFloat(frame.style.width) || frame.offsetWidth);
    const center = all.filter(frame => frame.dataset.dock === 'center');
    const tools = all.filter(frame => frame.dataset.dock === 'right' && !state.hidden.has(frame.dataset.appId));
    const agent = center.find(frame => frame.dataset.appId === state.agent) || center[0];
    const agents = agent ? [agent] : [];
    if (grid.parentElement && grid.parentElement.style.display !== 'none' && grid.parentElement.getAttribute('aria-hidden') !== 'true') {
      window.__libroActiveAgentID = agent?.dataset.appId || '';
    }
    const right = [tools.find(frame => frame.dataset.appId === state.right) || tools.at(-1)].filter(Boolean);
    const terminals = all.filter(frame => frame.dataset.dock === 'bottom');
    if (selected?.dataset.dock === 'bottom') state.bottomID = selected.dataset.appId;
    const terminal = terminals.find(frame => frame.dataset.appId === state.bottomID) || terminals[0];
    const bottomVisible = terminal && state.bottom && !full;
    // The agent keeps a fixed width, so opening, switching or resizing tools never reflows it.
    // Tools take the rest up to their own width. Where that is too narrow, the agent fills the window and tools open over it as a side sheet.
    // Cards sit apart by the grid gap.
    const gap = parseFloat(getComputedStyle(grid).columnGap) || 0;
    const agentFixed = Math.min(agentWidth(), grid.clientWidth);
    // Without an agent, an empty column takes its place, so the gap stays.
    const space = grid.clientWidth - gap - (agent ? agentFixed : 0);
    const narrow = !!agent && space < toolMinWidth;
    const maxTool = right[0]?.style.width.endsWith('%');
    const overlay = !full && right.length > 0 && (narrow || maxTool);
    // A side sheet leaves a strip of the agent visible; clicking it closes the sheet.
    const sheetWidth = frame => Math.min(width(frame), grid.clientWidth - (maxTool ? 0 : 48));
    const visible = full ? [full] : [...agents, ...right];
    const columns = (overlay ? agents : visible).map(frame => full ? grid.clientWidth + 'px' : frame.dataset.dock === 'center' ? (narrow ? 'minmax(0, 1fr)' : agentFixed + 'px') : Math.min(width(frame), space) + 'px');
    if (!center.length && !full) columns.unshift('minmax(0, 1fr)');
    // An overlay spans every column, so they must cover the grid for a MAX tool to reach its width.
    if (overlay && !narrow) columns.push('minmax(0, 1fr)');
    grid.style.gridTemplateColumns = columns.join(' ') || 'minmax(0, 1fr)';
    const terminalHeight = Number.isFinite(prefs.terminalHeight) ? Math.max(80, Math.min(prefs.terminalHeight, grid.clientHeight - 120)) + 'px' : 'minmax(80px, 25.2875%)';
    grid.style.gridTemplateRows = bottomVisible ? 'minmax(0, 1fr) ' + terminalHeight : 'minmax(0, 1fr)';
    if (terminal) resizeHandle(terminal, 'terminal');
    tools.forEach(frame => resizeHandle(frame, 'tools'));
    all.forEach(frame => {
      const index = visible.indexOf(frame);
      const show = index >= 0 || (frame === terminal && bottomVisible);
      frame.dataset.dockVisible = String(!!show);
      frame.inert = !show;
      const isOverlay = overlay && frame === right[0];
      frame.dataset.toolOverlay = String(isOverlay);
      // Beside the agent, a tool grows from its right edge.
      frame.dataset.toolBeside = String(!!agent && frame.dataset.dock === 'right' && !isOverlay);
      frame.style.left = isOverlay ? Math.max(0, grid.clientWidth - sheetWidth(frame)) + grid.scrollLeft + 'px' : '';
      // Hidden projects measure 0px wide; they get their sheet width when shown.
      if (isOverlay && grid.clientWidth) frame.style.setProperty('max-width', sheetWidth(frame) + 'px', 'important'); else if (!isOverlay) frame.style.maxWidth = '';
      frame.style.justifySelf = frame.dataset.dock === 'center' || frame.dataset.dock === 'right' && !isOverlay ? 'stretch' : 'start';
      frame.style.gridRow = frame === terminal && !full ? '2' : '1';
      frame.style.gridColumn = frame === terminal && !full ? '1 / -1' : String(index + 1 + (!center.length && !full ? 1 : 0));
      if (isOverlay) frame.style.gridColumn = '1 / -1';
      if (frame === terminal && !frame.querySelector('[data-hide-bottom]')) {
        const hide = button('Hide terminal (keep running)', 'expand_more', bottom);
        hide.dataset.hideBottom = ''; frame.querySelector('[data-app-toolbar]').append(hide);
      }
    });
    const placeholder = grid.querySelector(':scope > .ws-empty');
    // An agent started in a left project opens it again.
    if (center.length && leftProject && grid.dataset.workspaceProject === leftProject) leaveProject('');
    if (center.length || full) placeholder?.remove();
    else if (!placeholder || placeholder.dataset.closed !== String(closedWorkspace(grid.dataset.workspaceProject)) || placeholder.dataset.closed !== 'true' && placeholder.dataset.branch !== mainBranch(grid)) { placeholder?.remove(); grid.append(empty('center', grid)); }
    let tabs = grid.parentElement.querySelector('.ws-tool-tabs');
    if (!tabs) { tabs = node('div', 'ws-tool-tabs'); tabs.setAttribute('aria-label', 'Agents and tools'); grid.before(tabs); }
    // Tool panels share one width, so one size button in the rail serves them all.
    const toolFrames = all.filter(frame => frame.dataset.dock === 'right');
    // Agents show their name, numbered when there are several; the session title is the tooltip.
    const label = frame => frame.dataset.dock === 'center' && center.length > 1 ? frame.dataset.appName + ' ' + (center.indexOf(frame) + 1) : frame.dataset.appName;
    const signature = [...center, ...toolFrames, ...(terminals.length > 1 ? terminals : [])].map(frame => [frame.dataset.appId, label(frame), frame.dataset.selected, frame.dataset.dock, frame.dataset.dockVisible, frame.dataset.dock === 'center' && frame.dataset.taskTitle || label(frame)]);
    const addAgent = center.length > 0 && grid.dataset.managed !== 'true';
    if (tabs.dataset.signature !== JSON.stringify([signature, addAgent])) {
      // The thread chips stay, so a chip being dragged survives the redraw.
      tabs.dataset.signature = JSON.stringify([signature, addAgent]); tabs.replaceChildren(...tabs.querySelectorAll(':scope > #workspace-thread-chips'));
      signature.forEach(([id, name, shown, dock, visible, title]) => {
        const group = node('div', 'ws-agent-tab ws-tool-tab-group'); group.dataset.selected = shown; group.dataset.visible = visible; group.dataset.tabDock = dock;
        const tab = node('button', 'ws-tool-tab', name); tab.type = 'button'; tab.title = title; tab.setAttribute('aria-pressed', shown);
        tab.onclick = () => {
          if (dock === 'center' && grid.querySelector('[data-tool-overlay=true][data-dock-visible=true]')) {
            all.filter(frame => frame.dataset.dock === 'right').forEach(frame => state.hidden.add(frame.dataset.appId));
          }
          if (dock === 'right' && shown === 'true') {
            state.hidden.add(id);
            if (id === window.__libroSelectedApp) restoreAgentFocus(grid); else refresh();
          }
          else select(id);
        };
        // Middle click closes the panel, like a browser tab.
        // Cancelling the press stops autoscroll, which would swallow the click.
        tab.onmousedown = event => { if (event.button === 1) event.preventDefault(); };
        tab.onauxclick = event => { if (event.button === 1) { event.preventDefault(); call('app.close', {id}); } };
        group.append(tab);
        if (dock === 'center' && center.length > 1) {
          const close = button('Close ' + name, 'close', () => call('app.close', {id}));
          close.classList.add('ws-agent-tab-close'); group.append(close);
        }
        tabs.append(group);
        if (addAgent && id === center.at(-1).dataset.appId) {
          const add = button('New agent panel', 'add', newAgentPanel);
          add.classList.add('ws-agent-add'); tabs.append(add);
        }
      });
    }
    tabs.hidden = signature.length === 0;
    if (grid === activeGrid()) { renderToolSize(grid, right[0] || toolFrames[0]); renderThreadChips(); }
    window.libroVoice?.refresh();
  }
  function renderToolSize(grid, sizeFrame) {
    const sizes = document.getElementById('workspace-tool-size'); if (!sizes) return;
    const size = sizeFrame?.querySelector('[data-size-trigger]')?.textContent || '';
    const options = [...(sizeFrame?.querySelectorAll('[data-resize-width]') || [])].map(option => [option.dataset.resizeWidth, option.textContent, option.getAttribute('aria-label'), option.getAttribute('aria-pressed')]);
    const signature = JSON.stringify([grid.id, sizeFrame?.dataset.appId, size, options]);
    if (sizes.dataset.signature === signature) return;
    sizes.dataset.signature = signature; sizes.replaceChildren();
    if (!sizeFrame) return;
    const pixels = size.match(/^(\d+)PX$/);
    const trigger = node('button', 'ws-size-trigger', pixels ? '' : size); trigger.type = 'button';
    trigger.dataset.sizeTrigger = ''; trigger.title = 'Tool panel size';
    if (pixels) { trigger.classList.add('ws-size-custom'); trigger.append(node('span', '', pixels[1]), node('span', '', 'PX')); }
    trigger.setAttribute('aria-label', 'Tool panel size: ' + size); trigger.setAttribute('aria-expanded', 'false'); trigger.setAttribute('aria-controls', 'tool-sizes-' + grid.id);
    const picker = node('div', 'ws-size-picker'); picker.id = 'tool-sizes-' + grid.id; picker.setAttribute('popover', 'auto'); picker.setAttribute('role', 'group'); picker.setAttribute('aria-label', 'Tool panel size');
    options.forEach(([width, text, label, pressed]) => {
      const option = node('button', '', text); option.type = 'button';
      option.dataset.resizeWidth = width; option.setAttribute('aria-label', label); option.setAttribute('aria-pressed', pressed);
      option.onclick = () => { picker.hidePopover(); window.__libroResizeApp(sizeFrame.dataset.appId, width, sid); };
      picker.append(option);
    });
    sizes.append(trigger, picker);
  }
  function maximize(id) {
    maximized = maximized === id ? '' : id;
    refresh();
    window.__libroCenterSelectedApp();
  }
  function navigate(delta) {
    const grid = activeGrid(); if (!grid) return;
    const apps = frames(grid);
    const index = apps.findIndex(frame => frame.dataset.appId === window.__libroSelectedApp);
    const next = apps[Math.max(0, Math.min(apps.length - 1, index + delta))];
    if (next) select(next.dataset.appId);
  }
  let savedWidth = 'md';
  let settingsFocus;
  function settings() {
    if (!document.getElementById('workspace-settings').hidden) { closeSettings(); return; }
    settingsFocus = document.activeElement;
    call('settings.open');
  }
  function themePreference() {
    try {
      const mode = localStorage.getItem('theme');
      return mode === 'dark' || mode === 'light' ? mode : 'system';
    } catch (_) {
      return 'system';
    }
  }
  function saveTheme(mode) {
    if (!['system', 'light', 'dark'].includes(mode)) return;
    const status = document.getElementById('workspace-theme-status');
    try {
      window.setTheme(mode);
      status.textContent = '';
      return true;
    } catch (_) {
      document.getElementById('workspace-theme').value = themePreference();
      status.textContent = 'Could not save theme. Please try again.';
      return false;
    }
  }
  function saveAgentAutoUpdate(value) {
    const status = document.getElementById('agent-auto-update-status');
    try {
      status.textContent = 'Saving…';
      call('settings.agent-updates', {enabled:value === 'on'});
      return null;
    } catch (_) {
      document.getElementById('agent-auto-update').value = window.__libroAgentAutoUpdate === false ? 'off' : 'on';
      status.textContent = 'Could not save. Please try again.';
      return false;
    }
  }
  function agentUpdatesSaved(ok, enabled, initialize = false) {
    if (enabled !== null) window.__libroAgentAutoUpdate = enabled;
    document.getElementById('agent-auto-update').value = window.__libroAgentAutoUpdate === false ? 'off' : 'on';
    document.getElementById('agent-auto-update-status').textContent = ok ? '' : 'Could not save. Please try again.';
    if (!initialize) settingsSaveFinished(ok, 'Could not save automatic updates. Please try again.');
  }
  let savedThreadAgent = '';
  function fillThreadAgents() {
    const select = document.getElementById('default-thread-agent');
    select.replaceChildren(new Option('Choose manually', ''));
    (window.__libroPlugins || []).filter(p => p.dock === 'center' && p.type === 'terminal' && !p.disabled && !p.removed).forEach(p => select.add(new Option(p.name, p.id)));
    select.value = [...select.options].some(option => option.value === savedThreadAgent) ? savedThreadAgent : '';
  }
  function saveThreadAgent(agent) {
    document.getElementById('default-thread-agent').disabled = true;
    document.getElementById('default-thread-agent-status').textContent = 'Saving…';
    call('settings.thread-agent', {agent});
  }
  function threadAgentSaved(ok, agent) {
    savedThreadAgent = agent;
    fillThreadAgents();
    document.getElementById('default-thread-agent').disabled = false;
    document.getElementById('default-thread-agent-status').textContent = ok ? 'Saved.' : 'Could not save. Choose an enabled agent and try again.';
    settingsSaveFinished(ok);
  }
  function savePageTools(enabled) {
    const select = document.getElementById('page-tools-autoexecute');
    const status = document.getElementById('page-tools-autoexecute-status');
    if (select) select.disabled = true;
    if (status) status.textContent = 'Saving…';
    call('settings.page-tools', {autoexecute: !!enabled});
  }
  function pageToolsSaved(ok, enabled) {
    window.__libroPageToolsAutoExecute = !!enabled;
    const select = document.getElementById('page-tools-autoexecute');
    const status = document.getElementById('page-tools-autoexecute-status');
    if (select) { select.disabled = false; select.value = enabled ? 'on' : 'off'; }
    if (status) status.textContent = ok ? 'Saved.' : 'Could not save. Try again.';
    settingsSaveFinished(ok);
  }
  function addAgentEnvironment(name = '', saved = false) {
    const row = node('div', 'ws-settings-row ws-agent-command-row ws-environment-row');
    const key = node('input', 'ws-agent-command');
    key.dataset.environmentName = ''; key.value = name; key.placeholder = 'VARIABLE_NAME'; key.required = true;
    key.autocomplete = 'off'; key.spellcheck = false; key.setAttribute('aria-label', 'Environment variable name');
    const value = node('input', 'ws-agent-command');
    value.dataset.environmentValue = ''; value.type = 'password'; value.placeholder = saved ? 'Saved value' : 'Value';
    value.autocomplete = 'new-password'; value.setAttribute('aria-label', name ? name + ' value' : 'Environment variable value');
    if (!saved) value.required = true;
    row.dataset.originalName = saved ? name : '';
    row.append(key, value, button('Remove variable', 'delete_outline', () => row.remove()));
    document.getElementById('agent-environment-rows').append(row);
    if (!saved) key.focus();
    return row;
  }
  function fillAgentEnvironment(names = []) {
    document.getElementById('agent-environment-rows').replaceChildren();
    names.forEach(name => addAgentEnvironment(name, true));
  }
  function saveAgentEnvironment(form) {
    const entries = [...form.querySelectorAll('.ws-environment-row')].map(row => ({
      name: row.querySelector('[data-environment-name]').value,
      value: row.querySelector('[data-environment-value]').value,
      originalName: row.dataset.originalName || '',
    }));
    form.querySelector('[role=status]').textContent = 'Saving…';
    call('settings.agent-environment', {entries});
  }
  function agentEnvironmentSaved(ok, message, names) {
    const form = document.getElementById('agent-environment-form');
    form.querySelector('[role=status]').textContent = message;
    if (ok) fillAgentEnvironment(names);
    settingsSaveFinished(ok, message);
  }
  function saveVoice() {
    const key = document.getElementById('openrouter-key');
    document.getElementById('voice-status').textContent = 'Saving…';
    call('settings.voice', {key:key.value, clearKey:key.dataset.clear === '1'});
  }
  function fillVoice(voice) {
    const key = document.getElementById('openrouter-key');
    key.value = ''; delete key.dataset.clear;
    key.placeholder = voice.savedKey ? 'Saved key' : 'sk-or-…';
  }
  function voiceSaved(ok, voice) {
    if (ok) fillVoice(voice);
    document.getElementById('voice-status').textContent = ok ? 'Saved.' : 'Could not save voice settings. Please try again.';
    window.libroVoice?.poll();
    settingsSaveFinished(ok);
  }
  function clearOpenRouterKey() {
    const key = document.getElementById('openrouter-key');
    key.value = ''; key.dataset.clear = '1'; key.placeholder = 'Key will be removed on Save';
  }
  function showSettings(width, commands = {}, bindings = toolKeys, threadAgent = '', pageToolsAutoExecute = false, environment = [], voice = {savedKey:false}, agentUpdates = window.__libroAgentAutoUpdate) {
    window.__libroAgentAutoUpdate = agentUpdates;
    window.__libroPageToolsAutoExecute = !!pageToolsAutoExecute;
    savedThreadAgent = threadAgent;
    fillThreadAgents();
    document.getElementById('default-thread-agent-status').textContent = '';
    document.getElementById('notification-sound').value = prefs.notificationSound === false ? 'off' : 'on';
    document.getElementById('notification-sound-status').textContent = '';
    fillVoice(voice);
    document.getElementById('voice-typing').value = prefs.voiceTyping === false ? 'off' : 'on';
    document.getElementById('move-working-threads').value = prefs.moveWorkingThreads === true ? 'on' : 'off';
    document.getElementById('thread-tabs').value = prefs.threadTabs === true ? 'on' : 'off';
    document.getElementById('agent-width').value = String(agentWidth());
    document.getElementById('voice-status').textContent = '';
    document.getElementById('agent-auto-update').value = agentUpdates === false ? 'off' : 'on';
    document.getElementById('agent-auto-update-status').textContent = '';
    document.getElementById('page-tools-autoexecute').value = pageToolsAutoExecute ? 'on' : 'off';
    document.getElementById('page-tools-autoexecute-status').textContent = '';
    document.getElementById('workspace-theme').value = themePreference();
    document.getElementById('workspace-theme-status').textContent = '';
    fillAgentEnvironment(environment);
    document.querySelector('#agent-environment-form [role=status]').textContent = '';
    toolKeys = bindings; fillToolKeys(bindings); updateToolHints();
    document.querySelectorAll('#tool-key-status, [data-tool-key-status]').forEach(status => status.textContent = '');
    document.getElementById('agent-command-rows').replaceChildren();
    document.getElementById('tool-command-rows').replaceChildren();
    window.__libroPlugins.filter(p => p.dock === 'right' && ['terminal', 'url'].includes(p.type) && !['terminal', 'browser', 'files', 'repos'].includes(p.id) && !p.removed).forEach(p => addAgentRow(p, p.type === 'url' ? p.url : p.command, true));
    removedAgents = Object.fromEntries(window.__libroPlugins.filter(p => p.removed && p.dock === 'center' && p.type === 'terminal').map(p => [p.id, true]));
    window.__libroPlugins.filter(p => !p.removed && p.dock === 'center' && p.type === 'terminal').forEach(p => addAgentRow(p, commands[p.id] || p.command));
    document.querySelector('#agent-commands-form [role=status]').textContent = '';
    savedWidth = width;
    document.getElementById('default-panel-width').value = width;
    document.getElementById('workspace-settings-status').textContent = '';
    document.getElementById('settings-save-status').textContent = '';
    document.getElementById('workspace-settings').hidden = false;
    document.querySelectorAll('.ws-project').forEach(project => project.inert = true);
    document.getElementById('workspace-settings-title').focus();
  }
  function closeSettings() {
    if (settingsSaveSteps) return;
    document.getElementById('workspace-settings').hidden = true;
    document.querySelectorAll('.ws-project').forEach(project => project.inert = false);
    if (settingsFocus?.isConnected) settingsFocus.focus();
  }
  function saveSettings(width) {
    document.getElementById('default-panel-width').disabled = true;
    document.getElementById('workspace-settings-status').textContent = 'Saving…';
    call('settings.width', {width});
  }
  let settingsSaveSteps = null;
  function saveAllSettings() {
    if (settingsSaveSteps) return;
    const page = document.getElementById('workspace-settings');
    for (const form of page.querySelectorAll('form')) if (!form.reportValidity()) return;
    const value = id => document.getElementById(id).value;
    const agent = value('default-thread-agent'), width = value('default-panel-width');
    const theme = value('workspace-theme'), sound = value('notification-sound'), voiceTyping = value('voice-typing'), moveWorkingThreads = value('move-working-threads'), threadTabs = value('thread-tabs'), agentPanelWidth = value('agent-width'), pageTools = value('page-tools-autoexecute') === 'on';
    settingsSaveSteps = [
      () => saveAgentCommand(document.getElementById('agent-commands-form')),
      () => saveTools(document.getElementById('tool-commands-form')),
      () => saveAgentEnvironment(document.getElementById('agent-environment-form')),
      saveVoice,
      () => settingsSaveFinished(saveAgentAutoUpdate(value('agent-auto-update')), 'Could not save automatic updates. Please try again.'),
      () => saveThreadAgent(agent),
      () => savePageTools(pageTools),
      () => saveSettings(width),
      () => {
        const ok = saveTheme(theme) && saveNotificationSound(sound) && saveVoiceTyping(voiceTyping) && saveMoveWorkingThreads(moveWorkingThreads) && saveThreadTabs(threadTabs) && saveAgentWidth(agentPanelWidth);
        settingsSaveFinished(ok, 'Could not save appearance, sound, voice typing, thread layout, or agent panel width. Please try again.');
      },
    ];
    page.querySelector('.ws-settings-content').inert = true;
    document.getElementById('settings-save').disabled = true;
    document.getElementById('settings-cancel').disabled = true;
    document.getElementById('settings-save-status').textContent = 'Saving…';
    settingsSaveFinished(true);
  }
  function settingsSaveFinished(ok, message = 'Could not save all settings. Please try again.') {
    if (ok === null) return;
    if (!settingsSaveSteps) return;
    if (ok && settingsSaveSteps.length) { settingsSaveSteps.shift()(); return; }
    settingsSaveSteps = null;
    document.querySelector('#workspace-settings .ws-settings-content').inert = false;
    document.getElementById('settings-save').disabled = false;
    document.getElementById('settings-cancel').disabled = false;
    document.getElementById('settings-save-status').textContent = ok ? '' : message;
    if (ok) window.__libroShowToast?.('Settings saved', '', 'success');
  }
  let removedAgents = {};
  let draggedAgentRow = null;
  function addAgentRow(plugin, command, toolRow = false) {
    const row = node('div', 'ws-settings-row ws-agent-command-row ws-agent-config-row');
    row.dataset.toolType = plugin.type || 'terminal';
    row.dataset.agentId = plugin.id; row.dataset.custom = String(!!plugin.custom);
    const name = node('input', 'ws-agent-command');
    name.value = plugin.name; name.placeholder = toolRow ? (plugin.type === 'url' ? 'Website name' : 'Tool name') : 'Agent name'; name.required = true; name.setAttribute('aria-label', toolRow ? 'Tool name' : 'Agent name'); name.dataset.agentName = '';
    const input = node('input', 'ws-agent-command'); input.id = 'agent-command-' + plugin.id; input.dataset.agentCommand = plugin.id;
    input.value = command || ''; input.placeholder = 'CLI command'; input.required = true; input.spellcheck = false; input.setAttribute('aria-label', plugin.name ? plugin.name + ' command' : 'Custom agent command');
    if (toolRow && plugin.type === 'url') { input.type = 'url'; input.placeholder = 'https://example.com'; input.setAttribute('aria-label', 'Website URL'); }
    const toggle = node('label', 'ws-agent-enabled');
    const checkbox = node('input', ''); checkbox.type = 'checkbox'; checkbox.checked = !plugin.disabled; checkbox.dataset.agentEnabled = '';
    checkbox.setAttribute('aria-label', 'Enable ' + (plugin.name || 'custom agent'));
    toggle.append(checkbox);
    const remove = button(toolRow ? 'Remove tool' : 'Remove agent', 'delete_outline', () => {
      if (checkbox.checked) return;
      if (toolRow) { if (!window.__libroPlugins.some(p => p.id === plugin.id)) { row.remove(); return; } row.dataset.removed = 'true'; row.hidden = true; row.querySelectorAll('input').forEach(input => input.required = false); return; }
      if (window.__libroPlugins.some(p => p.id === plugin.id)) removedAgents[plugin.id] = true;
      row.remove();
      updateAgentOrderButtons();
    });
    remove.hidden = checkbox.checked;
    checkbox.onchange = () => {
      remove.hidden = checkbox.checked;
    };
    row.prepend(toggle, name, input); row.append(remove); document.getElementById(toolRow ? 'tool-command-rows' : 'agent-command-rows').append(row);
    if (toolRow) {
      const field = node('div', 'ws-tool-shortcut');
      const key = node('input', 'ws-agent-command');
      key.dataset.toolKey = plugin.id; key.readOnly = true; key.placeholder = 'Press shortcut';
      key.value = toolKeys[plugin.id] || '';
      key.setAttribute('aria-label', (plugin.name || 'Custom tool') + ' shortcut');
      key.setAttribute('aria-describedby', 'tool-shortcut-help');
      field.append(key, button('Clear shortcut', 'close', () => { setShortcutValue(key, ''); key.focus(); }));
      row.insertBefore(field, remove);
    }
    if (!toolRow) {
      const controls = node('div', 'ws-agent-order');
      const handle = button('Drag to reorder agent', 'drag_indicator', () => {});
      handle.classList.add('ws-agent-drag');
      handle.draggable = true;
      handle.ondragstart = event => {
        draggedAgentRow = row;
        event.dataTransfer.effectAllowed = 'move';
        event.dataTransfer.setData('text/plain', plugin.id);
        row.classList.add('ws-agent-dragging');
      };
      handle.ondragend = () => {
        draggedAgentRow = null;
        row.classList.remove('ws-agent-dragging');
        row.parentElement?.querySelectorAll('[data-agent-drop]').forEach(target => delete target.dataset.agentDrop);
      };
      row.ondragover = event => {
        if (!draggedAgentRow || draggedAgentRow === row || draggedAgentRow.parentElement !== row.parentElement) return;
        event.preventDefault();
        event.dataTransfer.dropEffect = 'move';
        row.parentElement.querySelectorAll('[data-agent-drop]').forEach(target => delete target.dataset.agentDrop);
        const bounds = row.getBoundingClientRect();
        row.dataset.agentDrop = event.clientY < bounds.top + bounds.height / 2 ? 'before' : 'after';
      };
      row.ondragleave = event => {
        if (!row.contains(event.relatedTarget)) delete row.dataset.agentDrop;
      };
      row.ondrop = event => {
        if (!draggedAgentRow || draggedAgentRow === row || draggedAgentRow.parentElement !== row.parentElement) return;
        event.preventDefault();
        const bounds = row.getBoundingClientRect();
        if (event.clientY < bounds.top + bounds.height / 2) row.before(draggedAgentRow); else row.after(draggedAgentRow);
        delete row.dataset.agentDrop;
        updateAgentOrderButtons();
      };
      controls.append(handle);
      [-1, 1].forEach(direction => {
        const move = button(direction < 0 ? 'Move agent up' : 'Move agent down', direction < 0 ? 'arrow_upward' : 'arrow_downward', () => {
          const sibling = direction < 0 ? row.previousElementSibling : row.nextElementSibling;
          if (!sibling) return;
          if (direction < 0) sibling.before(row); else sibling.after(row);
          updateAgentOrderButtons();
          move.focus();
        });
        move.dataset.agentMove = String(direction);
        controls.append(move);
      });
      row.append(controls);
      updateAgentOrderButtons();
    }
    return row;
  }
  function updateAgentOrderButtons() {
    const rows = [...document.getElementById('agent-command-rows').children];
    rows.forEach((row, i) => row.querySelectorAll('[data-agent-move]').forEach(move => {
      move.disabled = Number(move.dataset.agentMove) < 0 ? i === 0 : i === rows.length - 1;
    }));
  }
  function applyToolIcon(entry, plugin) {
    if (!plugin.icon?.startsWith('data:image/')) return;
    const image = node('img', 'ws-tool-icon');
    image.alt = ''; image.style.display = 'none';
    image.onerror = () => image.remove();
    image.onload = () => { const fallback = entry.querySelector('i'); if (fallback) fallback.remove(); image.style.display = ''; };
    entry.prepend(image); image.src = plugin.icon;
  }
  function addCustomTool(type = 'terminal') {
    addAgentRow({id:'custom-tool-' + crypto.randomUUID(), name:'', custom:true, type}, '', true).querySelector('[data-agent-name]').focus();
  }
  function saveTools(form) {
    const tools = window.__libroPlugins.filter(p => p.dock === 'right' && p.removed);
    form.querySelectorAll('[data-agent-id]').forEach(row => tools.push({id:row.dataset.agentId, name:row.querySelector('[data-agent-name]').value.trim(), [row.dataset.toolType === 'url' ? 'url' : 'command']:row.querySelector('[data-agent-command]').value, type:row.dataset.toolType, dock:'right', custom:row.dataset.custom === 'true', disabled:!row.querySelector('[data-agent-enabled]').checked, removed:row.dataset.removed === 'true'}));
    form.querySelector('[role=status]').textContent = 'Saving…';
    const bindings = {...toolKeys};
    document.querySelectorAll('#workspace-settings [data-tool-key]').forEach(input => {
      bindings[input.dataset.toolKey] = input.value;
    });
    form.querySelectorAll('[data-agent-id][data-removed=true] [data-tool-key]').forEach(input => bindings[input.dataset.toolKey] = '');
    call('settings.tools', {tools, bindings});
  }
  function toolsSaved(plugins, message, bindings) {
    const form = document.getElementById('tool-commands-form');
    form.querySelector('[role=status]').textContent = message;
    if (plugins) { window.__libroPlugins = plugins; if (bindings) { toolKeys = bindings; fillToolKeys(bindings); updateToolHints(); } refresh(); }
    settingsSaveFinished(!!plugins, message);
  }
  function addCustomAgent() {
    addAgentRow({id:'custom-' + crypto.randomUUID(), name:'', custom:true}, '').querySelector('input').focus();
  }
  function saveAgentCommand(form) {
    const commands = {}, disabled = {}, custom = [], names = {}, order = [];
    form.querySelectorAll('[data-agent-id]').forEach(row => {
      const id = row.dataset.agentId, command = row.querySelector('[data-agent-command]').value;
      order.push(id);
      names[id] = row.querySelector('[data-agent-name]').value.trim();
      commands[id] = command; disabled[id] = !row.querySelector('[data-agent-enabled]').checked;
      if (row.dataset.custom === 'true') custom.push({id, name:row.querySelector('[data-agent-name]').value.trim(), command, type:'terminal', dock:'center', custom:true});
    });
    form.querySelector('[role=status]').textContent = 'Saving…';
    Object.keys(removedAgents).forEach(id => disabled[id] = true);
    call('settings.agent-command', {commands, disabled, custom, names, order, removed:removedAgents});
  }
  function agentCommandSaved(message, plugins, ok = true) {
    const form = document.getElementById('agent-commands-form');
    form.querySelector('[role=status]').textContent = message;
    if (ok && plugins) {
      window.__libroPlugins = plugins;
      if (!settingsSaveSteps) fillThreadAgents();
      document.querySelectorAll('.ws-grid > .ws-empty').forEach(el => el.remove());
      refresh();
    }
    settingsSaveFinished(ok, message);
  }
  function settingsSaved(ok) {
    const select = document.getElementById('default-panel-width');
    if (ok) {
      savedWidth = select.value;
      refresh();
    } else select.value = savedWidth;
    select.disabled = false;
    document.getElementById('workspace-settings-status').textContent = ok ? 'Saved. New tool panels will use this width.' : 'Could not save. Please try again.';
    settingsSaveFinished(ok);
  }
  // A folded sidebar shows the project list over the panels; picking a row or tool, clicking outside, or Escape closes it.
  // Panel size and voice typing keep it open, since their popups live in it.
  // A closed list ignores hover until the pointer leaves the sidebar and the thread list button that opens it, so it does not reopen under the mouse.
  function projectMenu(open = root.dataset.sidebar !== 'open') {
    root.dataset.sidebar = open ? 'open' : 'closed';
  }
  document.addEventListener('click', event => {
    if (root.dataset.fold && (event.target.id === 'workspace-projects' || event.target.closest?.('.ws-project-row, .ws-tool-rail') && !event.target.closest('[data-size-badges], [data-voice-control]'))) projectMenu(false);
  });
  document.addEventListener('keydown', event => { if (event.key === 'Escape' && root.dataset.fold && root.dataset.sidebar !== 'closed') projectMenu(false); });
  document.addEventListener('pointerover', event => { if (root.dataset.sidebar === 'closed' && !event.target.closest?.('#workspace-projects, [data-thread-list]')) delete root.dataset.sidebar; });
  narrowWindow.addEventListener('change', () => { foldState(); projectMenu(false); });
  window.libroWorkspace = {agentUpdatesSaved, voiceSaved, clearOpenRouterKey, saveAllSettings, setShortcutValue, threadActionPalette, finishThread, discardThread, finishThreadPreview, finishThreadResult, applicationControl, childrenControl:command => applicationControl(command, 'children.control'), applicationResult,saveThreadAgent, threadAgentSaved, newThread, newBrowser, newTerminal, navigateBrowser, newAgentPanel, restartProject, beginProjectRestart, endProjectRestart, projectSettings, saveNotificationSound, saveTheme, savePageTools, pageToolsSaved, saveAgentEnvironment, agentEnvironmentSaved, addAgentEnvironment, saveTools, toolsSaved, addCustomTool, zoom, shortcutFor:id => toolKeys[id] || '', bound:key => Object.values(toolKeys).includes(key), select, restorePanelFocus, refresh, launcher, maximize, navigate, settings, showSettings, closeSettings, saveSettings, settingsSaved, saveToolKeys, resetToolKeys, toolKeysSaved, saveAgentCommand, agentCommandSaved, addCustomAgent, tool, bottom, projectMenu, toggleThreadList, toggleProjects, terminalExited, closeOtherPanels, threadRemoved, task:(id, open) => call('thread.task', {id, open}), openProject:name => call('project.switch', {name}), openWorktree:(project, path, branch) => call('worktree.switch', {project, path, branch}), createWorktree:branch => call('worktree.create', {branch}), beginOpening:target => beginSwitch(target), switchSettled};
  if (window.__libroAgentAutoUpdate == null) {
    const migrateUpdates = () => {
      if (typeof __ws === 'undefined' || !__ws.connected()) { setTimeout(migrateUpdates, 50); return; }
      call('settings.agent-updates', {enabled:prefs.agentAutoUpdate !== false, initialize:true});
    };
    migrateUpdates();
  }
  // Scroll the existing strip; never reparent running terminals or webviews.
  window.__libroScrollToApp = frame => {
    if (!frame?.dataset.appId) return;
    const strip = frame.parentElement;
    refresh();
    if (frame.dataset.dockVisible !== 'true' || frame.dataset.toolOverlay === 'true') return;
    const viewport = strip.getBoundingClientRect();
    const panel = frame.getBoundingClientRect();
    if (panel.left < viewport.left || panel.width > strip.clientWidth) strip.scrollLeft += panel.left - viewport.left;
    else if (panel.right > viewport.left + strip.clientWidth) strip.scrollLeft += panel.right - viewport.left - strip.clientWidth;
  };
  document.getElementById('main-area').addEventListener('scroll', event => {
    const grid = event.target;
    if (!grid.matches('[data-workspace-project]')) return;
    const overlay = grid.querySelector('[data-tool-overlay=true]');
    if (overlay) overlay.style.left = Math.max(0, grid.clientWidth - overlay.offsetWidth) + grid.scrollLeft + 'px';
  }, true);
  new ResizeObserver(schedule).observe(document.getElementById('main-area'));
  window.addEventListener('resize', schedule);
  root.addEventListener('pointerdown', event => {
    const frame = event.target.closest('[data-app-id]');
    if (frame?.querySelector('[data-terminal-app]') && !event.target.closest('[data-app-toolbar], [data-agent-prompts], button, a, input, select, [contenteditable=true]')) {
      requestAnimationFrame(() => {
        if (window.__libroSelectedApp === frame.dataset.appId) window.__libroFocusTerminalFrame?.(frame.dataset.appId);
      });
    }
    if (frame?.dataset.dock === 'center' && frame.parentElement.querySelector('[data-tool-overlay=true][data-dock-visible=true]')) {
      const grid = frame.parentElement;
      const state = dockState(grid);
      frames(grid).filter(panel => panel.dataset.dock === 'right').forEach(panel => state.hidden.add(panel.dataset.appId));
      window.__libroSelectedApp = frame.dataset.appId;
      refresh();
      call('app.select', {index:frames(grid).indexOf(frame), focus:false});
      return;
    }
    if (frame && frame.dataset.appId !== window.__libroSelectedApp) {
      // Select the panel without replacing the clicked control's focus.
      window.__libroSelectedApp = frame.dataset.appId;
      refresh();
      call('app.select', {index:frames(frame.parentElement).indexOf(frame), focus:false});
    }
  }, true);
  updateToolHints();
  refresh();
  if (window.__libroSelectedApp) select(window.__libroSelectedApp, false);
})();
