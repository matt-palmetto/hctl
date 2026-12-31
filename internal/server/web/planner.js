// Both planners use the hub's existing routine and rule stores.
function createPlanner({state, apiJSON, toast, esc, haDevices, haStale, haName, haIcon, refreshHA, rHeader, setView}) {
  const calendar = document.querySelector('#view-schedules');
  const library = document.querySelector('#view-scenes');
  const dialog = document.querySelector('#composer');
  const days = ['sun','mon','tue','wed','thu','fri','sat'];
  const title = s => String(s).replaceAll('_',' ').replace(/^./, c => c.toUpperCase());
  const count = (n, noun) => `${n} ${noun}${n === 1 ? '' : 's'}`;
  const post = (path, body, headers = {}) => apiJSON(path, {
    method:'POST', headers:{'Content-Type':'application/json', ...headers}, body:JSON.stringify(body)
  });
  const create = { 'If-None-Match':'*' };
  const canCapture = d => /^(light|switch)\./.test(d.entity_id) && d.actions?.includes('on') &&
    d.actions.includes('off') && ['on','off'].includes(d.state);
  const devices = () => haDevices('light','switch').filter(canCapture);
  const isScene = r => r.steps?.length === 1 && r.steps[0][0] === 'ha' && r.steps[0][1] === 'apply';
  const scenes = () => state.routines.filter(isScene);
  const targets = r => new Map(r.steps[0].slice(2).map(arg => arg.split('=')));
  const friendly = id => haDevices(id.split('.')[0]).find(d => d.entity_id === id)?.name || title(id.split('.').pop());
  const area = d => d.area || 'Unassigned';
  let agenda, hub, selectedDay = 0, filter = 'time', generation = 0;
  let busy = false;

  // Keep civil dates in the house's time zone, even across DST or travel.
  function hubOffset(rules) {
    const suffix = rules?.local_time?.match(/(Z|[+-]\d\d:\d\d)$/)?.[1];
    return suffix === 'Z' ? '+00:00' : suffix;
  }
  function local(instant, zone) {
    return new Intl.DateTimeFormat('sv-SE', {timeZone:zone, dateStyle:'short', timeStyle:'medium'})
      .format(new Date(instant)).split(' ');
  }
  function clock(at) {
    const [h,m,s] = at.split(':');
    return `${+h % 12 || 12}:${m}${+s ? ':'+s : ''} ${+h < 12 ? 'AM' : 'PM'}`;
  }
  function ruleEntry(r) {
    const trigger = r.trigger === 'sun' ? {kind:r.sun_event, offset:(r.offset_min || 0)*60} :
      r.trigger === 'schedule' ? {kind:'time', at:r.time+':00'} : {kind:r.kind || 'event'};
    const actions = isScene(r) ? [...targets(r)].map(([id,value]) => `${friendly(id)} · ${value}`) :
      [r.routine, ...(r.steps || []).map(step => step.slice(0,2).join(' '))].filter(Boolean);
    return {name:r.name, slug:r.slug, enabled:r.enabled, last:r.last_fired,
      triggers:[{...trigger, days:r.days}], actions};
  }
  function events() {
    const items = [...(agenda?.items || []), ...(hub?.rules || []).map(ruleEntry)];
    return items.flatMap(item => (item.triggers?.length ? item.triggers : [{kind:'details_unavailable'}])
      .map(t => {
        const sun = ['sunrise','sunset'].includes(t.kind);
        const actions = item.actions || [];
        const access = actions.some(a => /^(lock|cover|alarm_control_panel)\./.test(a));
        const icon = access ? (actions.some(a => a.startsWith('cover.')) ? 'cover' : 'lock') :
          actions.some(a => a.startsWith('media_player.')) ? 'media_player' : item.slug || actions.some(a => a.startsWith('light.')) ? 'light' : 'run';
        const offset = t.offset ? ` ${t.offset > 0 ? '+' : '−'}${Math.abs(t.offset)/60}m` : '';
        const label = sun ? title(t.kind)+offset : t.kind === 'time' ? '' : title(t.kind);
        return {item, t, access, icon, label, timed:sun || t.kind === 'time'};
      }));
  }
  function actionLabel(a) {
    const [service, ...rest] = a.split(' ');
    if (!service.includes('.')) return a;
    const action = title(service.split('.')[1]);
    return rest.length ? action+' · '+rest.join(' ').split(', ').map(friendly).join(', ') : action;
  }
  function row(e, zone, past) {
    const {item:r, t, icon, label, at} = e;
    const owner = r.slug ? 'hctl' : 'Home Assistant';
    const actions = (r.actions || []).map(a => r.slug ? a : actionLabel(a));
    const note = [label, actions[0], actions.length > 1 ? '+'+(actions.length-1) : '', r.conditional ? 'Conditional' : ''].filter(Boolean).join(' · ');
    const last = r.last && !isNaN(Date.parse(r.last)) ? new Date(r.last).toLocaleString('en-US',{timeZone:zone,dateStyle:'medium',timeStyle:'short'}) : '';
    return `<details class="plan-row${past?' elapsed':''}${r.enabled?'':' paused'}">
      <summary>
        <time>${at ? clock(at) : e.timed ? title(t.kind) : 'Event'}</time>
        <i class="plan-mark">${haIcon(icon, r.actions?.some(a => a.startsWith('lock.unlock')))}</i>
        <span><strong>${esc(r.name || r.entity_id)}</strong><small>${esc(note || owner)}</small></span>
        <span class="owner">${r.enabled ? owner : 'Paused'}</span>
      </summary>
      <div class="plan-detail">
        <small>${owner} · ${r.enabled ? 'Enabled' : 'Paused'}${e.timed ? ' · '+esc(t.days?.length ? t.days.map(title).join(', ') : 'Every day') : ''}
        ${last ? ' · Last triggered '+esc(last) : ''}</small>
        ${actions.length ? `<p>${actions.map(esc).join('<br>')}</p>` : ''}
        ${r.conditional ? '<p>Conditions or branches determine which actions run.</p>' : ''}
        ${r.link ? `<a class="ha-link" href="${esc(r.link)}" target="_blank" rel="noopener noreferrer">Edit in Home Assistant ↗</a>` : ''}
        ${r.slug ? `<button class="btn sm" data-plan="toggle" data-id="${esc(r.slug)}">${r.enabled?'Pause':'Enable'}</button>
          <button class="btn sm" data-plan="delete-rule" data-id="${esc(r.slug)}">Delete</button>` : ''}
      </div></details>`;
  }
  function drawAgenda() {
    if (state.view !== 'schedules') return;
    const zone = agenda?.zone || hubOffset(hub);
    const [today, now] = local(Date.now(), zone);
    const entries = events();
    const week = Array.from({length:7}, (_,i) => {
      const day = new Date(today+'T12:00Z');
      day.setUTCDate(day.getUTCDate()+i);
      const key = day.toISOString().slice(0,10), weekday = days[day.getUTCDay()];
      const rows = entries.filter(e => e.timed && (!e.t.days?.length || e.t.days.includes(weekday))).map(e => {
        let at = e.t.at;
        if (e.t.next) {
          const [date,time] = local(e.t.next, zone);
          if (date === key) at = time;
        }
        return {...e, at};
      }).sort((a,b) => (a.at || 'z').localeCompare(b.at || 'z'));
      return {rows, weekday, date:day.getUTCDate(), label:day.toLocaleDateString('en-US',{timeZone:'UTC', weekday:'long', month:'long',day:'numeric'})};
    });
    const upcoming = week.map((d,i) => d.rows.find(e => e.at && e.item.enabled && (i || e.at > now)));
    const nextIndex = upcoming.findIndex(Boolean), next = upcoming[nextIndex];
    const day = week[selectedDay];
    const triggers = entries.filter(e => !e.timed);
    const groups = {time:day.rows, access:[...day.rows,...triggers].filter(e => e.access), events:triggers};
    const labels = {time:'Schedule', access:'Access', events:'Events'};
    const rows = groups[filter];
    const hubZone = hubOffset(hub);
    const zoneNote = hubZone && agenda && local(Date.now(),hubZone).join() !== local(Date.now(),zone).join()
      ? `<p role="alert">Hub rules use hub time (UTC${esc(hubZone)}). Home Assistant uses ${esc(zone)}.</p>` : '';
    calendar.innerHTML = `<header class="subhead"><div><span class="lbl">${esc(agenda?.zone || (zone ? 'Hub · UTC'+zone : 'Local time'))} · ${clock(now.slice(0,5))}</span><h1>Schedules</h1></div>
      <button class="btn primary" data-plan="schedule" ${!state.inv?.ha?.configured ? 'hidden' : ''} ${!hub ? 'disabled' : ''}>+ New schedule</button></header>
      ${zoneNote}
      ${!agenda && state.inv?.ha?.configured ? '<p role="alert">Home Assistant schedules unavailable. Refresh to retry.</p>' : ''}
      ${!hub ? '<p role="alert">Hub rules unavailable.</p>' : ''}
      ${next ? `<button class="horizon" data-plan="day" data-id="${nextIndex}">
        <span class="lbl">Next timed trigger · ${nextIndex ? nextIndex === 1 ? 'Tomorrow' : title(week[nextIndex].weekday) : 'Today'}</span>
        <strong>${esc(next.item.name || next.item.entity_id)}</strong>
        <span class="num">${clock(next.at)} · ${next.item.slug ? 'hctl' : 'Home Assistant'}${next.item.conditional ? ' · Conditional' : ''}</span>
        <svg viewBox="0 0 520 170" fill="none" aria-hidden="true">
          <circle cx="319" cy="113" r="89" stroke="currentColor" stroke-dasharray="1 5" stroke-width="5"/>
          <circle cx="319" cy="113" r="70" stroke="currentColor" opacity=".4"/>
          <circle cx="319" cy="113" r="45" fill="#ffd4a1"/>
          <path d="M0 153Q148 51 289 110T530 51V177H0" fill="#623e34"/>
          <path d="M-10 83Q151 193 354 108T560 128V177H0" fill="#392928"/>
          <path d="M-10 124Q132 77 290 135T546 103V177H0" fill="#241e1d"/>
        </svg></button>` : ''}
      <div class="plan-days" aria-label="Week">${week.map((d,i) =>
        `<button data-plan="day" data-id="${i}" aria-pressed="${selectedDay === i && filter !== 'events'}" aria-label="${d.label}">
          ${i ? title(d.weekday) : 'Today'}<b>${d.date}</b><i>${d.rows.filter(e => e.item.enabled).slice(0,6).map(() => '<em></em>').join('')}</i></button>`).join('')}</div>
      <div class="plan-bar"><h2>${filter === 'events' ? 'Event triggers' : day.label}</h2>
        <div class="seg">${Object.entries(groups).map(([k,g]) => `<button data-plan="filter" data-id="${k}" class="${filter === k ? 'on' : ''}" aria-pressed="${filter === k}">${labels[k]} <small>${g.length}</small></button>`).join('')}</div>
      </div>
      <div class="plan-list">${rows.map(e => row(e,zone,!selectedDay && e.at && e.at < now)).join('') ||
        '<p class="empty-note">No matching triggers.</p>'}</div>
      <footer class="plan-bar"><small>${agenda ? 'Home Assistant · Updated '+clock(local(agenda.at, zone)[1]) : ''}</small>
        <button class="btn sm" data-plan="refresh">Refresh</button></footer>`;
  }

  async function loadAgenda(refresh = false) {
    const id = ++generation;
    if (!calendar.innerHTML) calendar.innerHTML = '<p role="status">Loading schedules…</p>';
    const [ha, rules] = await Promise.all([
      state.inv?.ha?.configured ? apiJSON('/api/ha/schedules'+(refresh?'?refresh=1':'')).catch(() => null) : null,
      apiJSON('/api/rules').catch(() => null)
    ]);
    if (id !== generation || state.view !== 'schedules') return;
    agenda = ha;
    hub = rules;
    drawAgenda();
  }

  function updateScenes() {
    if (state.view !== 'scenes' || !document.querySelector('#auth-card').hidden || dialog.open) return;
    const saved = scenes(), rooms = [...new Set(devices().map(area))];
    const scripts = haDevices('scene','script').filter(d => d.actions?.includes('run'));
    const html = `<header class="subhead"><div><span class="lbl">Lighting & outlets</span><h1>Scenes</h1></div>
      <button class="btn primary" data-plan="capture" ${haStale() || !rooms.length ? 'disabled' : ''}>+ New scene</button></header>
      <div class="scene-grid">${saved.map(r => `<article class="scene-tile">
        <span class="lbl">${count(targets(r).size,'device')}</span>
        <h2>${esc(r.name)}</h2>
        <p>${[...targets(r)].map(([id,v]) => `<span>${esc(friendly(id))} <b>${esc(v)}</b></span>`).join('')}</p>
        <div><button class="btn primary" data-plan="run" data-id="${esc(r.slug)}" ${haStale() || state.runningRoutine ? 'disabled' : ''}>Run</button>
        <button class="btn" data-plan="edit" data-id="${esc(r.slug)}">Edit</button>
        <button class="btn" data-plan="schedule" data-id="${esc(r.slug)}">Schedule</button></div>
      </article>`).join('')}</div>
      <div class="plan-bar"><h2>Capture a room</h2></div>
      <p class="lede">Start with the current levels. Saving leaves the room as it is.</p>
      <div class="scene-rooms">${rooms.map(room => `<button data-plan="capture" data-room="${esc(room)}" ${haStale()?'disabled':''}>
        ${haIcon('light')}<span>${esc(room)}<small>${count(devices().filter(d => area(d) === room).length,'device')}</small></span>+</button>`).join('') ||
        '<small>No controllable lights or switches available.</small>'}</div>
      ${scripts.length ? `<div class="plan-bar"><h2>Home Assistant</h2></div><div class="ha-keys">
        ${scripts.map(d => `<button class="key" data-a="ha|run|${esc(d.entity_id)}" ${haStale() || ['on','unavailable','missing'].includes(d.state)?'disabled':''}>${haIcon('run')}${esc(haName(d))}</button>`).join('')}
      </div>` : ''}`;
    if (html !== libraryHTML) {
      library.innerHTML = html;
      libraryHTML = html;
    }
  }
  let libraryHTML;
  function compose(heading, body, submit, save, extra = '') {
    dialog.innerHTML = `<form>
      <header><h2 id="composer-title">${heading}</h2><button type="button" data-plan="close" aria-label="Close">×</button></header>
      <div class="compose-body">${body}</div>
      <footer><small role="alert"></small>${extra}<button class="btn" type="button" data-plan="close">Cancel</button>
        <button class="btn primary" type="submit">${submit}</button></footer></form>`;
    dialog.querySelector('form').onsubmit = async event => {
      event.preventDefault();
      if (busy) return;
      busy = true;
      const button = dialog.querySelector('[type=submit]');
      button.disabled = true;
      try { await save(new FormData(event.target)); }
      catch (e) { dialog.querySelector('[role=alert]').textContent = e.message; }
      finally { busy = button.disabled = false; }
    };
    dialog.oncancel = e => { if (busy) e.preventDefault(); };
    if (!dialog.open) dialog.showModal();
  }
  const nameField = (name, locked = false) => `<label class="plan-field">Name<input maxlength="80" name="name" required
    value="${esc(name)}" placeholder="Evening glow" ${locked?'readonly':'autofocus'}></label>`;

  async function reloadLibrary(message) {
    dialog.close();
    try {
      const result = await apiJSON('/api/routines');
      state.routines = result.routines || [];
      state.revisions = result.revisions || {};
      setView('scenes');
      rHeader();
      updateScenes();
      toast(message);
    } catch { toast(message+'. Refresh to see your changes.', true); }
  }
  function match(r) {
    const revision = state.revisions[r.slug];
    if (!revision) throw new Error('Refresh to load the latest scene.');
    return {'If-Match':revision};
  }

  function editScene(r, room, copy = false, scheduleAfter = false) {
    const list = devices().sort((a,b) => area(a).localeCompare(area(b)));
    if (haStale() || !list.length) throw new Error('Waiting for current lights and switches.');
    const picked = r ? targets(r) : new Map();
    const missing = [...picked.keys()].filter(id => !list.some(d => d.entity_id === id));
    if (missing.length) throw new Error('Unavailable · '+missing.map(friendly).join(', '));
    const editing = r && !copy;
    const rows = list.map((d,i) => {
      const level = d.brightness ? Math.max(1,Math.round(d.brightness*100/255)) : 100;
      const value = picked.get(d.entity_id) || (d.dimmable && d.state === 'on' && d.brightness ? level+'%' : d.state);
      const checked = picked.has(d.entity_id) || room === area(d);
      return `${!i || area(list[i-1]) !== area(d) ? `<button type="button" class="room-pick" data-room="${esc(area(d))}">${esc(area(d))}<small>Select room</small></button>` : ''}
        <div class="scene-line" data-value="${esc(value)}">
          <label><input type="checkbox" ${checked?'checked':''}>${esc(haName(d))}</label>
          ${d.dimmable ? `<input type="range" min="1" max="100" aria-label="${esc(haName(d))} brightness" value="${value.endsWith('%') ? parseInt(value) : level}">` : ''}
          <div class="seg"><button type="button" data-value="off">Off</button><button type="button" data-value="on">On</button></div>
        </div>`;
    }).join('');
    const extra = editing ? '<button type="button" class="remove">Delete</button><button type="button" class="copy">Copy</button>' : '';
    compose(scheduleAfter ? 'First, create a scene' : editing ? 'Edit scene' : 'New scene', `${nameField(r ? r.name+(copy?' copy':'') : '', editing)}
      <p class="plan-help">Only checked devices change when you run this scene.</p>${rows}`,
      'Save scene', async data => {
        if (!picked.size) throw new Error('Choose at least one device.');
        if (haStale()) throw new Error('Current state unavailable.');
        const steps = [['ha','apply', ...[...picked].map(([id,value]) => id+'='+value)]];
        await post('/api/routines',{name:data.get('name'),steps},editing ? match(r) : create);
        await reloadLibrary('Scene saved');
        if (scheduleAfter) {
          const saved = scenes().find(scene => scene.name === data.get('name').trim());
          if (saved) await schedule(saved.slug);
        }
      }, extra);
    const lines = [...dialog.querySelectorAll('.scene-line')];
    const save = dialog.querySelector('[type=submit]');
    function sync(i, value) {
      const line = lines[i], check = line.querySelector('input'), id = list[i].entity_id;
      line.dataset.value = value;
      if (check.checked) picked.set(id,value); else picked.delete(id);
      line.classList.toggle('chosen',check.checked);
      line.querySelector('[data-value=on]').textContent = value.endsWith('%') ? value : 'On';
      line.querySelectorAll('button').forEach(b => b.classList.toggle('on',b.dataset.value === (value === 'off'?'off':'on')));
      save.textContent = (scheduleAfter ? 'Save & schedule · ' : 'Save scene · ')+picked.size;
      save.disabled = !picked.size;
    }
    lines.forEach((line,i) => {
      const check = line.querySelector('input'), range = line.querySelector('[type=range]');
      check.onchange = () => sync(i,line.dataset.value);
      line.querySelectorAll('button').forEach(b => b.onclick = () => { check.checked = true; sync(i,b.dataset.value); });
      if (range) range.oninput = () => { check.checked = true; sync(i,range.value+'%'); };
      sync(i,line.dataset.value);
    });
    dialog.querySelectorAll('.room-pick').forEach(b => b.onclick = () => {
      const members = lines.filter((line,i) => area(list[i]) === b.dataset.room);
      const include = members.some(line => !line.querySelector('input').checked);
      for (const line of members) {
        line.querySelector('input').checked = include;
        sync(lines.indexOf(line),line.dataset.value);
      }
    });
    if (editing) {
      dialog.querySelector('.copy').onclick = () => editScene(r,null,true);
      dialog.querySelector('.remove').onclick = async () => {
        if (busy || !confirm(`Delete “${r.name}”? Scheduled copies stay active.`)) return;
        try {
          await apiJSON('/api/routines?name='+encodeURIComponent(r.slug),{method:'DELETE',headers:match(r)});
          await reloadLibrary('Scene deleted');
        } catch (e) { dialog.querySelector('[role=alert]').textContent = e.message; }
      };
    }
  }

  async function schedule(slug) {
    if (!scenes().length) {
      setView('scenes');
      editScene(null,null,false,true);
      return;
    }
    const rules = await apiJSON('/api/rules');
    const list = scenes();
    const opts = list.map(r => `<option value="${esc(r.slug)}" ${r.slug === slug ? 'selected':''}>${esc(r.name)}</option>`);
    const zone = hubOffset(rules);
    compose('New schedule', `${nameField('')}
      <label class="plan-field">Scene<select name="scene">${opts.join('')}</select></label>
      <label class="plan-field">Time on hub ${zone ? '· UTC'+esc(zone) : ''}<input required type="time" name="time" value="18:00"></label>
      <span class="lbl">Repeat</span>
      <div class="repeat-days">${[...days.slice(1),'sun'].map(day => `<label><input type="checkbox" name="days" value="${day}" checked><span>${title(day)}</span></label>`).join('')}</div>
      <div class="preview"></div>
      <p class="plan-help">hctl will run this copy while the hub is online. Later scene edits won’t change the schedule.</p>`,
      'Enable schedule', async data => {
        const days = data.getAll('days');
        if (!days.length) throw new Error('Choose at least one day.');
        const scene = list.find(r => r.slug === data.get('scene'));
        const time = data.get('time');
        const rule = {name:data.get('name'), enabled:true, trigger:'schedule', time, days, steps:scene.steps};
        if (!confirm(`Enable “${rule.name}” at ${clock(time)} hub time on ${days.map(title).join(', ')}?\n\nA time within the last three minutes can trigger immediately.`)) return;
        await post('/api/rules',rule,create);
        dialog.close();
        filter = 'time';
        if (state.view !== 'schedules') setView('schedules'); else await loadAgenda();
        toast('Schedule enabled');
      });
    const form = dialog.querySelector('form');
    form.oninput = () => {
      const scene = list.find(r => r.slug === form.elements.scene.value);
      dialog.querySelector('.preview').textContent = [...targets(scene)].map(([id,v]) => friendly(id)+' '+v).join(' · ');
    };
    form.oninput();
  }

  async function run(r) {
    if (haStale() || state.runningRoutine) return;
    state.runningRoutine = r.slug;
    rHeader();
    updateScenes();
    try {
      const result = await post('/api/routines/run',{name:r.slug},match(r));
      if (!result.ok) throw new Error('Scene failed. Check Recent Commands.');
      toast(r.name+' · Accepted');
      setTimeout(refreshHA,2200);
    } finally { state.runningRoutine = null; rHeader(); updateScenes(); }
  }

  async function changeRule(id, remove) {
    const rule = hub.rules.find(r => r.slug === id);
    const verb = remove ? 'Delete' : rule.enabled ? 'Pause' : 'Enable';
    if (!confirm(`${verb} “${rule.name}”?`)) return;
    if (remove) await apiJSON('/api/rules?name='+encodeURIComponent(id), {method:'DELETE'});
    else await post('/api/rules/toggle',{name:id,enabled:!rule.enabled});
    await loadAgenda();
  }

  document.addEventListener('click', async event => {
    const button = event.target.closest('[data-plan]');
    if (!button || busy) return;
    const {plan,id,room} = button.dataset;
    const scene = scenes().find(r => r.slug === id);
    try {
      switch (plan) {
        case 'capture': editScene(null,room); break;
        case 'edit': editScene(scene); break;
        case 'run': await run(scene); break;
        case 'close': dialog.close(); break;
        case 'schedule': await schedule(id); break;
        case 'day': selectedDay = +id; if (filter === 'events' || button.classList.contains('horizon')) filter = 'time'; drawAgenda(); break;
        case 'filter': filter = id; drawAgenda(); break;
        case 'refresh': await loadAgenda(true); break;
        case 'toggle': case 'delete-rule': await changeRule(id,plan === 'delete-rule'); break;
      }
      if ((plan === 'day' || plan === 'filter') && event.detail === 0) calendar.querySelector(`button[data-plan="${plan}"][aria-pressed="true"]`)?.focus({preventScroll:true});
    } catch (e) { toast(e.message,true); }
  });
  setInterval(() => {
    if (state.view === 'schedules' && !document.hidden && !dialog.open && !calendar.querySelector('details[open]') &&
        !calendar.contains(document.activeElement) && document.querySelector('#auth-card').hidden) loadAgenda();
  }, 60000);
  function view() {
    if (state.view === 'schedules') loadAgenda();
    if (state.view === 'scenes') updateScenes();
  }
  return {view, canCapture, updateScenes};
}
