// Both planners use the hub's existing routine and rule stores.
function createPlanner({state, apiJSON, toast, esc, haDevice, haDevices, haStale, haName, haIcon, refreshHA, rHeader, setView}) {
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
  const canCapture = d => /^(light|switch)\./.test(d?.entity_id) && d.actions?.includes('on') &&
    d.actions.includes('off') && ['on','off'].includes(d.state);
  const devices = () => haDevices('light','switch').filter(canCapture);
  const isScene = r => r.steps?.length === 1 && r.steps[0][0] === 'ha' && r.steps[0][1] === 'apply';
  const scenes = () => state.routines.filter(isScene);
  const targets = r => new Map(r.steps[0].slice(2).map(arg => arg.split('=')));
  const friendly = id => haDevice(id)?.name || title(id.split('.').pop());
  const area = d => d.area || 'Unassigned';
  let agenda, hub, selectedDay = 0, filter = 'time', generation = 0;
  let busy = false;

  // Keep civil dates in the house's time zone, even across DST or travel.
  function hubOffset(rules) {
    const suffix = rules?.local_time?.match(/(Z|[+-]\d\d:\d\d)$/)?.[1];
    return suffix === 'Z' ? '+00:00' : suffix;
  }
  function local(instant, zone) {
    // Some browsers only support named zones in Intl.DateTimeFormat.
    if (/^[+-]/.test(zone)) {
      const origin = Date.parse('1970-01-01T00:00:00'+zone);
      return new Date(new Date(instant).getTime() - origin).toISOString().slice(0,19).split('T');
    }
    return new Intl.DateTimeFormat('sv-SE', {timeZone:zone, dateStyle:'short', timeStyle:'medium'})
      .format(new Date(instant)).split(' ');
  }
  function clock(at) {
    const [h,m,s] = at.split(':');
    return `${+h % 12 || 12}:${m}${+s ? ':'+s : ''} ${+h < 12 ? 'AM' : 'PM'}`;
  }
  function ruleEntry(r) {
    const trigger = r.trigger === 'sun' ? {kind:r.sun_event, offset:(r.offset_min || 0)*60} :
      r.trigger === 'schedule' ? {kind:'time', at:r.time.padStart(5,'0')+':00'} : {kind:r.kind || 'event'};
    const actions = isScene(r) ? [...targets(r)].map(([id,value]) => `${friendly(id)} · ${value}`) :
      [r.routine, ...(r.steps || []).map(step => step.slice(0,2).join(' '))].filter(Boolean);
    return {name:r.name, slug:r.slug, enabled:r.enabled, last:r.last_fired,
      triggers:[{...trigger, days:r.days?.map(d => d.toLowerCase())}], actions};
  }
  function events() {
    const items = [...(agenda?.items || []), ...(hub?.rules || []).map(ruleEntry)];
    return items.flatMap(item => (item.triggers?.length ? item.triggers : [{kind:'details_unavailable'}])
      .map(t => {
        const sun = ['sunrise','sunset'].includes(t.kind);
        const actions = item.actions || [];
        const access = actions.some(a => /^(lock|cover|alarm_control_panel)\.|^(garage|locks|august|adt) /.test(a));
        const icon = access ? (actions.some(a => /^(lock\.|locks |august )/.test(a)) ? 'lock' : 'cover') :
          actions.some(a => a.startsWith('media_player.')) ? 'media_player' : actions.some(a => /^(light|switch)\./.test(a)) ? 'light' : 'run';
        const offset = t.offset ? ` ${t.offset > 0 ? '+' : '−'}${Math.abs(t.offset)/60}m` : '';
        const label = sun ? title(t.kind)+offset : t.kind === 'time' ? '' : title(t.kind);
        return {item, t, access, icon, label, timed:sun || t.kind === 'time'};
      }));
  }
  function actionLabel(a) {
    const [service, ...rest] = a.split(' ');
    if (!service.includes('.')) return a;
    const verbs = {'cover.open_cover':'Open', 'cover.close_cover':'Close', 'script.turn_on':'Run script', 'scene.turn_on':'Set scene'};
    const action = verbs[service] || title(service.split('.')[1]);
    return rest.length ? action+' · '+rest.join(' ').split(', ').map(friendly).join(', ') : action;
  }
  function row(e, zone, past) {
    const {item:r, t, icon, label, at} = e;
    const owner = r.slug ? 'hctl' : 'Home Assistant';
    const actions = (r.actions || []).map(a => r.slug ? a : actionLabel(a));
    const note = [label, actions[0], actions.length > 1 ? '+'+(actions.length-1) : '', r.conditional ? 'Conditional' : ''].filter(Boolean).join(' · ');
    const last = r.last && !isNaN(Date.parse(r.last)) ? local(r.last,zone).join(' ') : '';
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
  let layout = 'timeline', selectedCluster = '';
  const fraction = time => {
    const [h,m,s] = time.split(':').map(Number);
    return (h*3600+m*60+(s || 0))/86400;
  };
  function timeline(rows, now, next, nextDay) {
    const lanes = [
      {name:'Access', icon:'lock', items:[]},
      {name:'Lighting', icon:'light', items:[]},
      {name:'Scenes', icon:'run', items:[]},
      {name:'Media', icon:'media_player', items:[]},
    ];
    const compact = calendar.clientWidth <= 760;
    const width = Math.max(1,calendar.clientWidth-(compact?88:210));
    for (const e of rows) {
      if (!e.at) continue;
      const lane = lanes[e.access ? 0 : e.icon === 'light' ? 1 : e.icon === 'media_player' ? 3 : 2];
      const x = fraction(e.at);
      const last = lane.items.at(-1);
      // Group labels by available pixels. Individual ticks stay at exact times.
      if (last && (x-last.x)*width < (compact ? 44 : 84)) last.events.push(e);
      else lane.items.push({x,events:[e],id:lane.name+'-'+e.at});
    }
    const active = lanes.flatMap(l => l.items).find(g => g.id === selectedCluster);
    const cursor = fraction(now)*100;
    const names = compact ? ['12a','6a','12p','6p','12a'] : ['12 AM','3 AM','6 AM','9 AM','Noon','3 PM','6 PM','9 PM','12 AM'];
    function pin(g) {
      const e = g.events[0];
      const caption = g.events.map(e => clock(e.at)+' · '+(e.item.name || e.item.entity_id)).join('\n');
      const aria = esc(caption);
      return `<button data-plan="cluster" data-id="${g.id}" aria-pressed="${active === g}" class="time-pin"
          title="${aria}" aria-label="${aria}" style="left:${g.x*100}%" ${g.events.every(e => !e.item.enabled)?'data-paused':''}>
          ${haIcon(e.icon,e.item.actions?.some(a => a.startsWith('lock.unlock')))}
          ${g.events.length>1?`<b>${g.events.length}</b>`:''}
          <span>${clock(e.at.slice(0,5))}</span></button>`;
    }
    const chart = `<section class="day-chart" aria-label="24 hour timeline">
      <div class="sky-banner">
        <div><span class="lbl">${next ? 'Next timed trigger' : 'Daily timeline'}</span>
        <h2>${next ? esc(next.item.name || next.item.entity_id) : count(rows.length,'trigger')}</h2>
        ${next ? `<small>${nextDay} · ${clock(next.at)}${next.item.conditional?' · Conditional':''}</small>` : ''}</div>
        <svg aria-hidden="true" viewBox="0 0 640 140" fill="none">
          <circle cx="420" cy="97" r="84" stroke="#ffe7bc" stroke-width="5" stroke-dasharray="1 6" opacity=".6"/>
          <circle cx="420" cy="97" r="69" stroke="#ffe7bc" opacity=".32"/>
          <circle cx="420" cy="97" r="40" fill="#ffdcaa"/>
          <path fill="#754533" d="M0 92Q140 37 308 81T522 63T670 59V150H0Z"/>
          <path fill="#402d2d" d="M0 140Q190 111 263 82T476 99T650 59V150H0Z"/>
          <path fill="#241d20" d="M0 92Q88 63 276 111T534 98T650 118V150H0Z"/>
        </svg>
      </div>
      <div class="chart-plot">
        <div class="axis">${names.map(n => `<span>${n}</span>`).join('')}</div>
        ${lanes.filter(l => l.items.length).map(l => `<div class="time-lane" data-lane="${l.name}">
          <div class="lane-label">${haIcon(l.icon)}<span>${l.name}</span></div>
          <div class="lane-track">${l.items.map(g => g.events.map(e => `<i style="left:${fraction(e.at)*100}%"></i>`).join('')+pin(g)).join('')}</div>
        </div>`).join('')}
        ${!selectedDay ? `<div class="now-line" style="left:${cursor}%"><span>${clock(now.slice(0,5))}</span></div>` : ''}
      </div>
      ${rows.some(e => !e.at) ? '<small class="untimed">Triggers without a precise time are listed below.</small>' : ''}
    </section>`;
    return {chart, active};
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
    const nextDay = nextIndex < 1 ? 'Today' : nextIndex === 1 ? 'Tomorrow' : title(week[nextIndex].weekday);
    const {chart, active} = layout === 'timeline' && filter !== 'events' && rows.some(e => e.at)
      ? timeline(rows,now,next,nextDay) : {};
    const visible = active?.events || rows;
    const hubZone = hubOffset(hub);
    const instant = Date.now();
    const zoneNote = hubZone && agenda && local(instant,hubZone).join() !== local(instant,zone).join()
      ? `<p role="alert">Hub rules use hub time (UTC${esc(hubZone)}). Home Assistant uses ${esc(zone)}.</p>` : '';
    calendar.innerHTML = `<header class="subhead"><div><span class="lbl">${esc(agenda?.zone || (zone ? 'Hub · UTC'+zone : 'Local time'))} · ${clock(now.slice(0,5))}</span><h1>Schedules</h1></div>
      <button class="btn primary" data-plan="schedule" ${!state.inv?.ha?.configured ? 'hidden' : ''} ${!hub ? 'disabled' : ''}>+ New schedule</button></header>
      ${zoneNote}
      ${!agenda && state.inv?.ha?.configured ? '<p role="alert">Home Assistant schedules unavailable. Refresh to retry.</p>' : ''}
      ${!hub ? '<p role="alert">Hub rules unavailable.</p>' : ''}
      <div class="plan-days" aria-label="Week">${week.map((d,i) =>
        `<button data-plan="day" data-id="${i}" aria-pressed="${selectedDay === i && filter !== 'events'}" aria-label="${d.label}">
          ${i ? title(d.weekday) : 'Today'}<b>${d.date}</b><i>${d.rows.filter(e => e.item.enabled).slice(0,6).map(() => '<em></em>').join('')}</i></button>`).join('')}</div>
      <div class="plan-bar"><h2>${filter === 'events' ? 'Event triggers' : day.label}</h2>
        <div class="seg layout-toggle" aria-label="Schedule view">
          ${['timeline','list'].map(k => `<button data-plan="layout" data-id="${k}" aria-pressed="${layout===k}" class="${layout===k?'on':''}">${title(k)}</button>`).join('')}
        </div>
        <div class="seg">${Object.entries(groups).map(([k,g]) => `<button data-plan="filter" data-id="${k}" class="${filter === k ? 'on' : ''}" aria-pressed="${filter === k}">${labels[k]} <small>${g.length}</small></button>`).join('')}</div>
      </div>
      ${chart || ''}
      ${active ? `<div class="plan-bar"><h3>${count(visible.length,'trigger')} selected</h3><button class="btn sm" data-plan="cluster" data-id="">Show all</button></div>` : ''}
      <div class="plan-list">${visible.map(e => row(e,zone,!selectedDay && e.at && e.at < now)).join('') ||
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

  let currentScene, scriptTab = false, scriptQuery = '', libraryHTML;
  function sceneStage(scene, saved) {
    const entries = scene ? [...targets(scene)] : [];
    const levels = entries.map(([,v]) => v === 'off' ? 0 : v === 'on' ? 100 : parseInt(v));
    const light = levels.length ? Math.max(...levels)/100 : 0.7;
    const unavailable = haStale() || entries.some(([id]) => !canCapture(haDevice(id)));
    const id = esc(scene?.slug);
    return `${saved.length>1 ? `<div class="scene-picker">${saved.map(r =>
      `<button data-plan="select-scene" data-id="${esc(r.slug)}" aria-pressed="${scene===r}">${esc(r.name)}</button>`).join('')}</div>` : ''}
      <article class="scene-tile" style="--level:${light}">
        <img class="scene-art" src="/room.svg" alt="">
        <div class="scene-focus">
          <span class="lbl">${scene ? 'Scene preview · '+count(entries.length,'device') : 'Lighting & outlets'}</span>
          <h2>${scene ? esc(scene.name) : 'Save the mood'}</h2>
          ${scene ? `<div class="saved-levels">${entries.map(([id,v],i) =>
            `<span><i style="--fill:${levels[i]}%"></i>${esc(friendly(id))} <b>${esc(title(v))}</b></span>`).join('')}</div>` :
            '<p>Choose a room below to capture its lighting, or start with a blank scene.</p>'}
          <div class="stage-controls">
            ${scene ? `<button class="btn" data-plan="run" data-id="${id}" ${unavailable || state.runningRoutine ? 'disabled' : ''}>${haIcon('run')}${state.runningRoutine===scene.slug?'Running…':'Run scene'}</button>
            <button class="btn" data-plan="edit" data-id="${id}">Edit</button>
            <button class="btn" data-plan="schedule" data-id="${id}" ${unavailable?'disabled':''}>Schedule</button>` :
            `<button class="btn" data-plan="capture" ${unavailable?'disabled':''}>+ New scene</button>`}
          </div>
          ${scene && unavailable ? '<small>Waiting for all devices to be available.</small>' : ''}
        </div>
      </article>`;
  }

  function captureRooms(list) {
    const rooms = new Map();
    for (const d of list) {
      if (!rooms.has(area(d))) rooms.set(area(d),[]);
      rooms.get(area(d)).push(d);
    }
    return `<div class="plan-bar"><h2>Capture a room</h2><small>Start with the current levels</small></div>
      <div class="scene-rooms">${[...rooms].map(([room,members]) => {
        const on = members.filter(d => d.state === 'on').length;
        const rings = members.map((d,i) => {
          const y = 30-(d.state==='off' ? 4 : d.brightness ? Math.max(6,d.brightness/10) : 25);
          return `<rect x="${i*9}" y="${y}" width="5" height="${30-y}" rx="2.5" opacity="${d.state==='on'?1:0.38}"/>`;
        }).join('');
        return `<button data-plan="capture" data-room="${esc(room)}" ${haStale()?'disabled':''}>
          <svg aria-hidden="true" width="64" height="30" viewBox="0 0 ${Math.max(members.length*9,64)} 30" fill="currentColor">${rings}</svg>
          <span>${esc(room)}</span><small>${on ? on+' of '+members.length+' on' : count(members.length,'device')+' · Off'}</small>
          <b aria-hidden="true">+</b></button>`;
      }).join('') || '<small>No controllable lights or switches available.</small>'}</div>`;
  }

  function filterScripts() {
    let matches = 0;
    for (const b of library.querySelectorAll('.script-list button')) {
      b.hidden = !b.textContent.toLowerCase().includes(scriptQuery.trim().toLowerCase());
      if (!b.hidden) matches++;
    }
    library.querySelector('.script-empty').hidden = !!matches;
  }

  function updateScenes() {
    if (state.view !== 'scenes' || !document.querySelector('#auth-card').hidden || dialog.open) return;
    const saved = scenes(), list = devices();
    const scene = saved.find(r => r.slug === currentScene) || saved[0];
    const scripts = haDevices('scene','script').filter(d => d.actions?.includes('run'));
    const browse = scriptTab && scripts.length;
    const html = `<header class="subhead"><div><span class="lbl">Lighting & routines</span><h1>Scenes</h1></div>
      <div class="seg scene-source">
        <button data-plan="library" aria-pressed="${!browse}" class="${!browse?'on':''}">My scenes <small>${saved.length}</small></button>
        ${scripts.length ? `<button data-plan="scripts" aria-pressed="${!!browse}" class="${browse?'on':''}">Home Assistant <small>${scripts.length}</small></button>` : ''}
      </div>
      ${saved.length || browse ? `<button class="btn primary" data-plan="capture" ${haStale() || !list.length ? 'disabled' : ''}>+ New scene</button>` : ''}
      </header>
      ${browse ? `<input type="search" id="script-query" aria-label="Search scripts and scenes" placeholder="Search scripts and scenes">
        <div class="script-list">${scripts.map(d => `<button data-a="ha|run|${esc(d.entity_id)}" ${haStale() || ['on','unavailable','missing'].includes(d.state)?'disabled':''}>
          ${haIcon('run')}<span>${esc(haName(d))}</span><small>${esc(title(d.entity_id.split('.')[0]))}</small></button>`).join('')}</div>
          <p class="script-empty" hidden>No matches</p>` : sceneStage(scene,saved)+captureRooms(list)}`;
    if (html === libraryHTML) return;
    const prior = library.querySelector('#script-query');
    const focused = prior && prior === document.activeElement;
    library.innerHTML = libraryHTML = html;
    if (browse) {
      const input = library.querySelector('#script-query');
      input.value = scriptQuery;
      input.oninput = () => { scriptQuery = input.value; filterScripts(); };
      filterScripts();
      if (focused) {
        input.focus({preventScroll:true});
        input.setSelectionRange(prior.selectionStart,prior.selectionEnd);
      }
    }
  }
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

  async function reloadLibrary(message, name) {
    dialog.close();
    try {
      const result = await apiJSON('/api/routines');
      state.routines = result.routines || [];
      state.revisions = result.revisions || {};
      scriptTab = false;
      currentScene = scenes().find(r => r.name === name)?.slug;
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
    const missing = [...picked.keys()].filter(id => !canCapture(haDevice(id)));
    if (missing.length) throw new Error('Unavailable · '+missing.map(friendly).join(', '));
    const editing = r && !copy;
    // Keep the revision that supplied the editor, even if the page refreshes.
    const headers = editing ? match(r) : create;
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
        await post('/api/routines',{name:data.get('name'),steps},headers);
        await reloadLibrary('Scene saved',data.get('name').trim());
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
      const members = [...lines.keys()].filter(i => area(list[i]) === b.dataset.room);
      const include = members.some(i => !lines[i].querySelector('input').checked);
      for (const i of members) {
        lines[i].querySelector('input').checked = include;
        sync(i,lines[i].dataset.value);
      }
    });
    if (editing) {
      dialog.querySelector('.copy').onclick = () => editScene(r,null,true);
      dialog.querySelector('.remove').onclick = async () => {
        if (busy || !await ask({heading:`Delete “${r.name}”?`,detail:'Scheduled copies stay active.',action:'Delete scene',danger:true,icon:'light'})) return;
        try {
          await apiJSON('/api/routines?name='+encodeURIComponent(r.slug),{method:'DELETE',headers});
          await reloadLibrary('Scene deleted');
        } catch (e) { dialog.querySelector('[role=alert]').textContent = e.message; }
      };
    }
  }

  // A separate, labelled sheet keeps the editor intact when an action is cancelled.
  function ask({heading, detail, action, note = '', input = false, danger = false, icon = 'run'}) {
    const sheet = document.querySelector('#decision');
    if (sheet.open) return Promise.resolve(null);
    sheet.innerHTML = `<form method="dialog">
      <span class="decision-icon">${haIcon(icon)}</span>
      <h2 id="decision-title">${esc(heading)}</h2>
      <p>${esc(detail)}</p>
      ${note ? `<small>${esc(note)}</small>` : ''}
      ${input ? nameField('') : ''}
      <footer><button class="btn" formnovalidate value="cancel" ${input?'':'autofocus'}>Cancel</button>
        <button class="btn ${danger?'danger':'primary'}" value="proceed">${esc(action)}</button></footer>
    </form>`;
    sheet.returnValue = '';
    return new Promise(resolve => {
      sheet.onclose = () => {
        const accepted = sheet.returnValue === 'proceed';
        resolve(accepted ? (input ? sheet.querySelector('input').value : true) : null);
      };
      sheet.showModal();
    });
  }

  const orderedDays = [...days.slice(1),'sun'];
  function recurrence(repeat) {
    const key = repeat.join('');
    if (repeat.length === 7) return 'Every day';
    if (key === 'montuewedthufri') return 'Weekdays';
    if (key === 'satsun') return 'Weekends';
    return repeat.map(title).join(', ');
  }

  function nextRun(rule, zone) {
    const [today, now] = local(Date.now(),zone);
    const date = new Date(today+'T12:00Z');
    const at = rule.time+':00';
    const seconds = t => t.split(':').reduce((total,n) => total*60 + Number(n),0);
    const late = seconds(now)-seconds(at);
    for (let i = 0; i <= 7; i++) {
      if (rule.days.includes(days[date.getUTCDay()]) && (i || late < 180)) {
        if (!i && late >= 0) return {label:'May run immediately', immediate:true};
        const label = date.toLocaleDateString('en-US',{timeZone:'UTC',weekday:'short',month:'short',day:'numeric'});
        return {label:i === 0 ? 'Today' : i === 1 ? 'Tomorrow' : label};
      }
      date.setUTCDate(date.getUTCDate()+1);
    }
    return {label:'Choose a day'};
  }

  async function schedule(slug) {
    if (!scenes().length) {
      setView('scenes');
      editScene(null,null,false,true);
      return;
    }
    const rules = await apiJSON('/api/rules');
    const list = scenes(), zone = hubOffset(rules);
    const choice = list.find(r => r.slug === slug) || list[0];
    const timeField = (label,value,min,max) => `<input inputmode="numeric" maxlength="2" required
      name="${label}" aria-label="${title(label)}" value="${value}" data-min="${min}" data-max="${max}">`;
    compose('New schedule', `<section class="schedule-fields">
        ${nameField('')}
        <label class="plan-field">Scene<select name="scene">${list.map(r => `<option value="${esc(r.slug)}" ${r===choice?'selected':''}>${esc(r.name)}</option>`).join('')}</select></label>
        <div class="schedule-clock"><div><span class="lbl">Hub time</span><small>UTC${esc(zone)}</small></div>
          <div>${timeField('hour','06',1,12)}<b>:</b>${timeField('minute','00',0,59)}</div>
          <div class="period">${['AM','PM'].map(p => `<label><input type="radio" name="period" value="${p}" ${p==='PM'?'checked':''}><span>${p}</span></label>`).join('')}</div>
        </div>
        <div class="repeat-head">Repeat <div>${['Every day','Weekdays','Weekends'].map((s,i) => `<button type="button" data-repeat="${i}">${s}</button>`).join('')}</div></div>
        <div class="repeat-days">${orderedDays.map(day => `<label><input type="checkbox" name="days" value="${day}" checked><span>${title(day)}</span></label>`).join('')}</div>
        <p class="preview" aria-live="polite"></p>
      </section><section class="schedule-check" hidden></section>`,
      'Review schedule', async data => {
        const {rule,scene} = read(data);
        if (!rule.name || !rule.days.length || !rule.time) throw new Error('Enter a name, a valid time and at least one day.');
        const next = nextRun(rule, zone);
        if (review.hidden || (next.immediate && !reviewedImmediate)) {
          reviewedImmediate = next.immediate;
          review.innerHTML = `<div class="review-time">
              <span class="lbl">${esc(rule.name)}</span><strong>${clock(rule.time)}</strong>
              <span>${recurrence(rule.days)} · Hub time</span></div>
            <div class="review-row">First run <b>${next.label}</b></div>
            <div class="review-row">Scene <b>${esc(scene.name)}</b></div>
            ${[...targets(scene)].map(([id,v]) => `<div class="review-row">${esc(friendly(id))}<b>${esc(title(v))}</b></div>`).join('')}
            ${next.immediate ? '<p class="due-now">This time just passed. Enabling now can run the scene immediately.</p>' : ''}
            <p class="plan-help">hctl runs these levels while the hub is online. Later edits to the scene won’t change this schedule.</p>`;
          showStep(true);
          return;
        }
        await post('/api/rules',rule,create);
        dialog.close();
        filter = 'time';
        selectedDay = 0;
        selectedCluster = '';
        if (state.view !== 'schedules') setView('schedules'); else await loadAgenda();
        toast('Schedule enabled');
      }, '<button class="btn" type="button" data-back hidden>Back</button>');
    const form = dialog.querySelector('form');
    const review = form.querySelector('.schedule-check'), fields = form.querySelector('.schedule-fields');
    const back = form.querySelector('[data-back]'), submit = form.querySelector('[type=submit]');
    let reviewedImmediate = false;
    function showStep(check) {
      review.hidden = !check;
      fields.hidden = check;
      back.hidden = !check;
      form.querySelector('footer [data-plan=close]').hidden = check;
      form.querySelector('#composer-title').textContent = check ? 'Review schedule' : 'New schedule';
      submit.textContent = check ? 'Enable schedule' : 'Review schedule';
      form.querySelector('[role=alert]').textContent = '';
      form.querySelector('.compose-body').scrollTop = 0;
      (check ? back : form.elements.hour).focus();
    }
    back.onclick = () => showStep(false);
    function read(data) {
      const scene = list.find(r => r.slug === data.get('scene'));
      const hour = Number(data.get('hour'))%12 + (data.get('period')==='PM'?12:0);
      const valid = [...form.querySelectorAll('[inputmode]')].every(el => /^\d{1,2}$/.test(el.value) && +el.value >= +el.dataset.min && +el.value <= +el.dataset.max);
      const time = valid ? String(hour).padStart(2,'0')+':'+data.get('minute').padStart(2,'0') : '';
      return {scene,rule:{name:data.get('name').trim(),enabled:true,trigger:'schedule',time,days:data.getAll('days'),steps:scene.steps}};
    }
    form.querySelectorAll('[inputmode]').forEach(el => {
      el.onfocus = () => el.select();
      el.onblur = () => { if (el.value) el.value = el.value.padStart(2,'0'); };
      el.onkeydown = e => {
        if (!['ArrowUp','ArrowDown'].includes(e.key)) return;
        e.preventDefault();
        let value = +el.value+(e.key === 'ArrowUp'?1:-1);
        if (value > +el.dataset.max) value = +el.dataset.min;
        if (value < +el.dataset.min) value = +el.dataset.max;
        el.value = String(value).padStart(2,'0');
        form.oninput();
      };
    });
    const presets = form.querySelectorAll('[data-repeat]');
    presets.forEach((b,i) => b.onclick = () => {
      form.querySelectorAll('[name=days]').forEach((el,n) => el.checked = i === 0 || (i === 1 ? n < 5 : n >= 5));
      form.oninput();
    });
    form.oninput = () => {
      const {rule, scene} = read(new FormData(form));
      presets.forEach(b => b.setAttribute('aria-pressed',recurrence(rule.days) === b.textContent));
      const first = rule.time ? nextRun(rule,zone).label : 'Enter a valid time';
      form.querySelector('.preview').textContent = `${first} · ${scene.name} · ${count(targets(scene).size,'device')}`;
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
    const note = !remove && !rule.enabled && rule.trigger !== 'event'
      ? 'A trigger within the last three minutes may run immediately.' : '';
    if (!await ask({note, heading:`${verb} “${rule.name}”?`,detail:remove?'The original scene stays in your library.':rule.enabled?'Automatic runs will stop.':'The hub will resume automatic runs.',action:verb+' rule',danger:remove})) return;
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
        case 'scripts': case 'library': scriptTab = plan === 'scripts'; updateScenes(); break;
        case 'select-scene': currentScene = id; updateScenes(); break;
        case 'capture': editScene(null,room); break;
        case 'edit': editScene(scene); break;
        case 'run': await run(scene); break;
        case 'close': dialog.close(); break;
        case 'schedule': await schedule(id); break;
        case 'day': selectedDay = +id; selectedCluster = ''; if (filter === 'events') filter = 'time'; drawAgenda(); break;
        case 'cluster':
          selectedCluster = selectedCluster === id ? '' : id;
          drawAgenda();
          if (selectedCluster) {
            const first = calendar.querySelector('.plan-row');
            if (first) {
              first.open = true;
              first.querySelector('summary').focus({preventScroll:true});
              first.scrollIntoView({block:'nearest'});
            }
          }
          break;
        case 'layout': selectedCluster = ''; layout = id; if (filter === 'events') filter='time'; drawAgenda(); break;
        case 'filter': selectedCluster = ''; filter = id; drawAgenda(); break;
        case 'refresh': await loadAgenda(true); break;
        case 'toggle': case 'delete-rule': await changeRule(id,plan === 'delete-rule'); break;
      }
      if (['day','filter','layout'].includes(plan) && event.detail === 0) calendar.querySelector(`button[data-plan="${plan}"][aria-pressed="true"]`)?.focus({preventScroll:true});
    } catch (e) { toast(e.message,true); }
  });
  let resizeTimer;
  window.addEventListener('resize', () => {
    clearTimeout(resizeTimer);
    if (state.view === 'schedules' && layout === 'timeline' && !dialog.open) {
      resizeTimer = setTimeout(() => { if (!calendar.querySelector('details[open]')) drawAgenda(); },150);
    }
  });
  setInterval(() => {
    if (state.view === 'schedules' && !document.hidden && !dialog.open && !calendar.querySelector('details[open]') &&
        !calendar.contains(document.activeElement) && document.querySelector('#auth-card').hidden) loadAgenda();
  }, 60000);
  function view() {
    if (state.view === 'schedules') loadAgenda();
    if (state.view === 'scenes') updateScenes();
  }
  return {view, canCapture, updateScenes, ask};
}
