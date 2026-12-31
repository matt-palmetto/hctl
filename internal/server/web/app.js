(() => {
  'use strict';

  const $ = (s, r = document) => r.querySelector(s);
  const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
  const slug = s => String(s || '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '');
  const titleize = s => String(s || '')
    .replace(/[-_/]+/g, ' ')
    .replace(/\b\w/g, c => c.toUpperCase())
    .replace(/\b(Bbq|Tv|Av|Hrv|Cco|Led)\b/g, m => m.toUpperCase());

  const TOKEN_KEY = 'hctl_web_token';
  const FAV_KEY = 'hctl_fav_rooms_v2';
  const ORDER_KEY = 'hctl_room_order_v1';
  const PIN_CAMS_KEY = 'hctl_pin_cams_v1';
  const OFF_CAMS_KEY = 'hctl_nest_off_cams_v1';
  const THEME_KEY = 'hctl_theme';

  const DEFAULT_FAVS = ['living-room', 'kitchen', 'office', 'master-bedroom', 'theater', 'patio'];
  const DEFAULT_PIN_CAMS = [];
  const PRIMARY_DOOR_RE = /(gate|garage[-_]?door|front[-_]?door)/i;
  const GATE_CAM_RE = /gate|driveway|door|porch|yard|patio|pool|front/i;
  const GENERIC_CAM_RE = /^(camera-\d+|cam-\d+)/i;

  function loadList(key) {
    try {
      const raw = JSON.parse(localStorage.getItem(key) || 'null');
      if (Array.isArray(raw)) return raw;
    } catch {}
    return [];
  }
  function saveList(key, arr) {
    try { localStorage.setItem(key, JSON.stringify(arr)); } catch {}
  }

  function loadSet(key, fallback) {
    try {
      const raw = JSON.parse(localStorage.getItem(key) || 'null');
      if (Array.isArray(raw) && raw.length) return new Set(raw);
    } catch {}
    return new Set(fallback);
  }
  function saveSet(key, set) {
    try { localStorage.setItem(key, JSON.stringify([...set])); } catch {}
  }
  function loadOffCams() {
    try {
      const m = new Map();
      const obj = JSON.parse(localStorage.getItem(OFF_CAMS_KEY) || '{}');
      const now = Date.now();
      for (const [k, ts] of Object.entries(obj)) {
        if (now - ts < 10 * 60 * 1000) m.set(k, ts);
      }
      return m;
    } catch { return new Map(); }
  }
  function saveOffCams() {
    try { localStorage.setItem(OFF_CAMS_KEY, JSON.stringify(Object.fromEntries(state.offCams))); } catch {}
  }

  const state = {
    token: localStorage.getItem(TOKEN_KEY) || '',
    view: 'overview', // overview | rooms | cameras | systems
    info: null,
    inv: null,
    routines: [],
    runningRoutine: null,

    // Arrival & Access
    cams: [],
    camId: '',
    camURL: '',
    camTS: null,
    camLoading: false,
    nestStream: null,
    nestPlaying: false,
    nestOff: false,
    nestPC: null,
    nestSession: null,
    doors: [],
    armId: null,

    // Pool
    pool: null,

    // Unified Rooms (Lutron + Messana + WiiM + C4 merged per space)
    rooms: [],
    floors: [],
    roomFloor: 'all',
    roomQuery: '',
    favRooms: loadSet(FAV_KEY, DEFAULT_FAVS),
    roomOrder: loadList(ORDER_KEY),
    levels: {},
    lightsSyncing: false,
    lightsSynced: false,

    // Climate, Audio, Cinema, Air Quality, AVR
    climate: null,
    speakers: [],
    groups: [],
    c4Room: null,
    c4SourceSlug: '',
    c4Status: null,
    awair: [],
    kef: [],
    avr: [],

    // Camera Wall
    wallFilter: 'named',
    wallCols: 3,
    wallPeers: new Map(),
    wallObserver: null,
    wallGen: 0,
    pinCams: loadSet(PIN_CAMS_KEY, DEFAULT_PIN_CAMS),
    nestSnaps: {},
    offCams: loadOffCams(),
    spotlightId: null,

    // Systems & Automations
    auditEntries: null,
    timeline: null,
    rules: null,
    sunTimes: null,
    unifi: null,
    adt: null,
    mGraph: {
      range: '24h',
      zones: ['living-room'],
      showTarget: true,
      showDuty: true,
      showHum: true,
      showDew: false,
      showBuf: false,
      sortBy: 'duty',
      data: null,
      loading: false,
    },
  };

  let toastTimer, armTimer, sseAbort;
  function toast(msg, isErr = false) {
    const el = $('#toast');
    el.textContent = msg;
    el.classList.toggle('err', isErr);
    el.classList.add('show');
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => el.classList.remove('show'), isErr ? 4200 : 2500);
  }

  function authHeaders(extra = {}) {
    const h = { 'X-Hctl-UI': '1', ...extra };
    if (state.token) h['Authorization'] = 'Bearer ' + state.token;
    return h;
  }

  async function apiFetch(path, opts = {}) {
    const res = await fetch(path, { ...opts, headers: authHeaders(opts.headers || {}) });
    if (res.status === 401) { showAuth(); throw new Error('unauthorized'); }
    return res;
  }

  async function apiJSON(path, opts = {}) {
    const res = await apiFetch(path, opts);
    const data = await res.json().catch(() => ({}));
    if (!res.ok) {
      const err = new Error(data.error || `HTTP ${res.status}`);
      err.code = data.code || '';
      err.status = res.status;
      throw err;
    }
    return data;
  }

  async function hctlExec(args, { parseJSON = false, silent = false } = {}) {
    const data = await apiJSON('/api/exec', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ args }),
    });
    if (data.exit_code !== 0) {
      const errMsg = (data.stderr || data.stdout || 'command failed').trim().split('\n')[0];
      if (!silent) toast(`${args.join(' ')} — ${errMsg}`, true);
      throw new Error(errMsg);
    }
    return parseJSON ? JSON.parse(data.stdout || 'null') : (data.stdout || '');
  }

  function showAuth(msg = '') {
    $('#decision').close('cancel');
    $('#composer').close();
    ['#view-overview', '#view-rooms', '#view-cameras', '#view-systems', '#view-scenes', '#view-schedules'].forEach(s => $(s).hidden = true);
    $('#auth-card').hidden = false;
    const err = $('#auth-err');
    err.textContent = msg;
    err.hidden = !msg;
  }

  const ico = d => `<svg viewBox="0 0 24 24" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round">${d}</svg>`;
  const twilightSVG = () => `<svg class="placeholder" viewBox="0 0 640 360" preserveAspectRatio="xMidYMid slice" aria-hidden="true"><defs>
    <linearGradient id="sky" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#1C2A3A"/><stop offset=".48" stop-color="#4F6378"/><stop offset=".8" stop-color="#C4896A"/><stop offset="1" stop-color="#F2C48D"/></linearGradient>
    <linearGradient id="drive" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="#4D4741"/><stop offset="1" stop-color="#1E1C1A"/></linearGradient>
    <radialGradient id="glow"><stop offset="0" stop-color="#FFDDA8" stop-opacity=".85"/><stop offset="1" stop-color="#FFDDA8" stop-opacity="0"/></radialGradient>
    <pattern id="slats" width="8" height="9" patternUnits="userSpaceOnUse"><rect width="8" height="6.5" fill="#2B241E"/></pattern>
  </defs>
  <rect width="640" height="220" fill="url(#sky)"/>
  <circle cx="440" cy="206" r="110" fill="url(#glow)" opacity=".6"/>
  <rect y="220" width="640" height="140" fill="url(#drive)"/>
  <rect x="168" y="158" width="304" height="132" fill="url(#slats)"/>
  <path d="M0 172h152v118H0zM488 172h152v118H488z" fill="#3B342D"/>
  <rect x="150" y="150" width="20" height="140" fill="#4C4238"/><rect x="470" y="150" width="20" height="140" fill="#4C4238"/>
  <rect x="157" y="178" width="6" height="16" rx="1" fill="#FFE6BD"/><rect x="477" y="178" width="6" height="16" rx="1" fill="#FFE6BD"/>
  </svg>`;

  /* ---------- Inventory & Unified Room Model ---------- */
  function parseFloor(path) {
    const parts = String(path || '').split('/').map(s => s.trim()).filter(Boolean);
    if (parts.length >= 2 && /^floor\s*\d+/i.test(parts[0])) return parts[1];
    if (parts.length >= 2) return parts[0];
    return 'Other';
  }
  function prettyRoomName(r) {
    const parts = String(r.path || '').split('/').map(s => s.trim()).filter(Boolean);
    return parts.length ? parts[parts.length - 1] : titleize(r.slug);
  }
  function prettyLoadName(loadSlug) {
    const idx = loadSlug.indexOf('/');
    return titleize(idx >= 0 ? loadSlug.slice(idx + 1) : loadSlug);
  }

  function findClimateZone(roomSlug) {
    const zones = state.climate?.zones || [];
    if (!zones.length) return null;
    const exact = zones.find(z => z.slug === roomSlug);
    if (exact) return exact;
    return null;
  }

  function findRoomSpeaker(roomSlug) {
    if (!state.speakers.length) return null;
    const aliases = {
      'living-room': ['living-room-ceiling', 'living-room-tv'],
      'master-bathroom': ['master-bath'],
      'master-deck': ['master-balcony'],
      'play-area': ['play-room'],
    };
    for (const cand of [roomSlug, ...(aliases[roomSlug] || [])]) {
      const m = state.speakers.find(s => s.slug === cand);
      if (m) return m;
    }
    return null;
  }

  function speakerGroupInfo(sp) {
    if (!sp) return null;
    const byIP = Object.fromEntries(state.speakers.map(s => [s.ip, s]));
    for (const g of state.groups) {
      if (g.leader.slug === sp.slug) {
        return {
          role: 'leader',
          leader: g.leader,
          followerSlugs: (g.followers || []).map(f => byIP[f.ip]?.slug || slug(f.name)),
        };
      }
      if ((g.followers || []).some(f => f.ip === sp.ip || slug(f.name) === sp.slug)) {
        return { role: 'follower', leader: g.leader, followerSlugs: [] };
      }
    }
    return { role: 'solo', leader: sp, followerSlugs: [] };
  }

  function zoneScheduleInfo(z) {
    const isCool = z.season === 'cooling';
    const on = !!(isCool ? z.schedule_cool_on : z.schedule_heat_on);
    const name = z.schedule_name || '';
    const hasSched = !!name || (isCool ? (z.schedule_cool_id != null && z.schedule_cool_id >= 0) : (z.schedule_heat_id != null && z.schedule_heat_id >= 0));
    return { name: name || (hasSched ? 'Scheduled' : ''), on, hasSched };
  }

  function ingestInventory(inv) {
    state.inv = inv;

    // Cameras (Ring + WebRTC Nest)
    const cams = [];
    for (const d of (inv.ring?.devices || [])) {
      if (d.category === 'doorbell' || d.category === 'camera') {
        cams.push({ id: 'ring:' + d.slug, source: 'ring', slug: d.slug, name: d.name });
      }
    }
    for (const d of (inv.nest?.devices || [])) {
      if ((d.category === 'camera' || d.category === 'doorbell') && (!d.protocols?.length || d.protocols.includes('WEB_RTC'))) {
        cams.push({ id: 'nest:' + d.slug, source: 'nest', slug: d.slug, name: d.name });
      }
    }
    state.cams = cams;
    if (state.cams.length && !state.cams.some(c => c.id === state.camId)) {
      state.camId = state.cams[0].id;
    }

    // Doors & Gates (Lutron CCOs + August locks)
    const doors = [];
    for (const cco of (inv.lutron?.doors_and_gates || [])) {
      doors.push({ id: 'cco:' + cco, kind: 'cco', slug: cco, name: titleize(cco), primary: PRIMARY_DOOR_RE.test(cco) });
    }
    for (const lk of (inv.august?.locks || [])) {
      doors.push({ id: 'lock:' + lk.slug, kind: 'lock', slug: lk.slug, name: lk.name + ' Lock', status: lk.status || 'unknown', battery: lk.battery, primary: true });
    }
    state.doors = doors;

    // Deduplicate rooms with identical slug across different floors (e.g. Exterior/Office vs Living Floor/Office)
    const rawRooms = (inv.lutron?.rooms || []).filter(r => (r.lights?.length || 0) + (r.shades?.length || 0) > 0);
    const slugCounts = {};
    for (const r of rawRooms) slugCounts[r.slug] = (slugCounts[r.slug] || 0) + 1;

    const floorSet = new Set();
    state.rooms = rawRooms.map(r => {
      const floor = parseFloor(r.path);
      floorSet.add(floor);
      const baseName = prettyRoomName(r);
      const isDup = slugCounts[r.slug] > 1;
      const isExt = /exterior/i.test(floor);
      const key = isDup ? `${r.slug}@${slug(floor)}` : r.slug;
      const displayName = (isDup && isExt) ? `${baseName} Exterior` : baseName;
      // Keep canonical slug for favorite matching on the primary indoor room
      const favKey = (isDup && isExt) ? `${r.slug}-exterior` : r.slug;
      return {
        key,
        favKey,
        lutronSlug: r.slug,
        name: displayName,
        floor,
        lights: r.lights || [],
        shades: r.shades || [],
      };
    });

    const floorOrder = ['Living Floor', '2nd Floor', 'Downstairs', 'Exterior'];
    state.floors = [...floorSet].sort((a, b) => {
      const ia = floorOrder.indexOf(a), ib = floorOrder.indexOf(b);
      if (ia !== -1 || ib !== -1) return (ia === -1 ? 99 : ia) - (ib === -1 ? 99 : ib);
      return a.localeCompare(b);
    });

    // Control4 Theater
    const c4Rooms = inv.c4?.rooms || [];
    const theater = c4Rooms.find(r => r.slug === 'theater') || c4Rooms[0];
    if (theater) {
      state.c4Room = theater;
      const atv = (inv.c4?.items || []).find(i => i.room_slug === theater.slug && /apple/i.test(i.slug + i.name));
      state.c4SourceSlug = atv ? atv.slug : `${theater.slug}/appletv`;
    }

    if (!state.speakers.length && inv.wiim?.speakers?.length) {
      state.speakers = inv.wiim.speakers.map(s => ({ ...s, status: { state: 'stop', volume: 0, muted: false } }));
    }
  }

  function applyHubState(st) {
    if (!st) return;
    if (st.inventory) ingestInventory(st.inventory);
    if (st.pool) state.pool = st.pool;
    if (st.messana) state.climate = st.messana;
    if (Array.isArray(st.wiim_speakers)) state.speakers = st.wiim_speakers;
    if (Array.isArray(st.wiim_groups)) state.groups = st.wiim_groups;
    if (Array.isArray(st.august)) {
      for (const lk of st.august) {
        const d = state.doors.find(x => x.id === 'lock:' + lk.slug);
        if (d) { d.status = lk.status; d.battery = lk.battery; }
      }
    }
    if (st.c4_theater?.variables) {
      const vars = Object.fromEntries(st.c4_theater.variables.map(v => [v.varName, v.value]));
      state.c4Status = {
        power: vars.POWER_STATE === '1',
        volume: parseInt(vars.CURRENT_VOLUME || '50', 10) || 0,
        muted: vars.IS_MUTED === '1',
      };
    }
    if (st.lutron_levels && typeof st.lutron_levels === 'object') {
      for (const [k, v] of Object.entries(st.lutron_levels)) state.levels[k] = Math.round(v);
    }
    if (st.lutron_synced) state.lightsSynced = true;
    if (st.nest_snaps && typeof st.nest_snaps === 'object') state.nestSnaps = st.nest_snaps;
    if (st.unifi) state.unifi = st.unifi;
    if (st.adt) state.adt = st.adt;
    if (Array.isArray(st.awair)) state.awair = st.awair;
    if (Array.isArray(st.kef)) state.kef = st.kef;
    if (Array.isArray(st.avr)) state.avr = st.avr;
  }

  /* ---------- Home Assistant ---------- */
  // Keep HA identity separate from Lutron slugs. All actions travel through
  // the same audited CLI as a terminal invocation.
  let ha = null, haLoading = false, haFailed = false;
  const haPending = new Map();
  const haDomain = d => d.entity_id.split('.')[0];
  const haName = d => d.name || d.entity_id;
  let devicesByID = new Map();
  const haDevice = id => devicesByID.get(id);
  const haDevices = (...domains) => (ha?.devices || []).filter(d => domains.includes(haDomain(d)));
  const haStale = () => haFailed || !ha || Date.now() - Date.parse(ha.at) > 30000;
  const haLabel = s => String(s).replaceAll('_', ' ').replace(/^./, x => x.toUpperCase());
  const haTime = t => t ? new Date(t).toLocaleTimeString([], { hour:'numeric', minute:'2-digit', second:'2-digit' }) : '';
  const haRooms = () => {
    const rooms = new Map();
    for (const d of haDevices('light','switch','fan','media_player')) {
      const room = d.area || 'Unassigned';
      if (!rooms.has(room)) rooms.set(room, []);
      rooms.get(room).push(d);
    }
    return [...rooms].sort(([a],[b]) => a === 'Unassigned' ? 1 : b === 'Unassigned' ? -1 : a.localeCompare(b));
  };

  function haIcon(kind, active = false) {
    const paths = {
      cover: '<path d="M2 21V8l10-5 10 5v13M5 21V10h14v11M5 13h14"/>' +
        (active ? '' : '<path d="M5 16h14M5 19h14"/>'),
      lock: '<rect x="5" y="10" width="14" height="11" rx="2"/><path d="M12 14v3M8 10V7a4 4 0 0 1 8 0' + (active ? '' : 'v3') + '"/>',
      light: '<path d="M9 17c0-3-4-4-4-9a7 7 0 0 1 14 0c0 5-4 6-4 9zM10 20h4M11 23h2"/>',
      switch: '<rect x="4" y="2" width="16" height="20" rx="5"/><path d="M9 8v3m6-3v3m-4 5h2"/>',
      media_player: '<rect x="2" y="4" width="20" height="14" rx="2"/><path d="M8 21h8m-6-13 5 3-5 3z"/>',
      run: '<path d="M6 4l13 8-13 8z"/>',
    };
    return `<svg aria-hidden="true" width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.55" stroke-linejoin="round" stroke-linecap="round">${paths[kind] || paths.light}</svg>`;
  }

  function haControl(d, action, toggle = false) {
    if (haPending.has(d.entity_id)) return '<small role="status">Checking…</small>';
    if (haStale() || !d.actions?.includes(action) || ['missing','unavailable'].includes(d.state)) return '';
    const key = 'ha|' + action + '|' + d.entity_id;
    if (toggle) return sw(d.state === 'on', key, haName(d));
    return `<button class="btn sm" data-a="${esc(key)}" aria-label="${esc(haLabel(action)+' '+haName(d))}">${esc(haLabel(action))}</button>`;
  }

  function haRoomCards(all) {
    const query = all ? state.roomQuery.trim().toLowerCase() : '';
    return haRooms().map(([name, devices]) => {
      const items = devices.filter(d => (all || haDomain(d) !== 'media_player' || d.state === 'playing') &&
        [name,haName(d),d.entity_id].some(s => s.toLowerCase().includes(query)));
      if (!items.length) return '';
      const on = items.filter(d => d.state === 'on').length;
      return `<article class="room-card"><header class="ha-row"><h3>${esc(name)}</h3>
        ${all && items.some(planner.canCapture) ? `<button class="ha-link" data-plan="capture" data-room="${esc(name)}">+ Scene</button>` : `<small>${on ? on + ' on' : ''}</small>`}</header>
        ${items.map(d => {
          const lit = ['playing','on'].includes(d.state);
          const bad = ['unavailable','unknown','missing'].includes(d.state);
          const canSwitch = ['on','off'].includes(d.state) && haDomain(d) !== 'media_player';
          return `<div class="ha-row" title="${esc(d.entity_id)}">
            <span class="ha-glyph ${lit?'lit':''}">${haIcon(haDomain(d))}</span>
            <span class="ha-name">${esc(haName(d))}</span>
            ${canSwitch && haControl(d,d.state === 'on'?'off':'on',true) ||
              `<small class="${bad?'ha-warn':''}">${esc(haLabel(d.state))}</small>`}</div>`;
        }).join('')}</article>`;
    }).join('');
  }

  function haOverview() {
    const access = haDevices('cover','lock');
    const scripts = haDevices('script','scene').filter(d => d.actions?.includes('run'));
    const rooms = haRoomCards(false);
    const count = ha.incidents.reduce((n,i) => n + i.affected.length,0);
    return `<div class="ha-line"><span><i class="dot ${haStale()?'err':''}"></i>${haStale()?'Last known state':'Home Assistant'} · ${esc(haTime(ha.at))}</span>
      <button class="ha-link" data-a="view|systems">${count ? count + ' entities need attention' : 'Systems'} →</button></div>
      ${access.length ? `<section class="card ha-entry"><header class="sh"><h2>Doors &amp; locks</h2><span class="sub">Access</span></header>
        <div class="ha-points">${access.map(d => {
          const open = ['open','unlocked'].includes(d.state);
          return `<div class="ha-row"><span class="ha-access-icon ${open?'lit':''}">${haIcon(haDomain(d), open)}</span>
            <span class="ha-name">${esc(haName(d))}<small class="${open?'ha-warn':''}">${esc(haLabel(d.state))} · ${esc(haLabel(d.platform))}</small></span>
            ${haControl(d,d.actions?.[0])}</div>`;
        }).join('')}</div></section>` : ''}
      ${scripts.length ? `<details class="ha-scripts"><summary>Scripts &amp; scenes <small class="num">${scripts.length}</small></summary>
        <div class="ha-keys">${scripts.map(d => `<button class="key" data-a="ha|run|${esc(d.entity_id)}" ${haStale()||haPending.has(d.entity_id)||['on','missing','unavailable'].includes(d.state)?'disabled':''}>${haIcon('run')}${esc(haName(d))}</button>`).join('')}</div></details>` : ''}
      ${rooms ? `<section class="section-block"><div class="block-head"><div><span class="lbl">Home Assistant</span><h2>Rooms</h2></div><button class="btn sm" data-a="view|rooms">All rooms →</button></div><div class="room-grid">${rooms}</div></section>` : ''}`;
  }

  function haSystems() {
    const labels = { unifiprotect: 'UniFi Protect', webostv: 'LG webOS TV', cast: 'Google Cast', mobile_app: 'Mobile App' };
    const total = ha.incidents.reduce((n, i) => n + i.affected.length, 0);
    return `<header class="sh"><div><h2>Home Assistant</h2>
      <small>${total ? total + ' affected entities across ' + ha.incidents.length + ' groups' : 'No reported issues'}</small></div>
      <span class="sub">${haStale() ? 'Stale' : esc(haTime(ha.at))}</span></header>
      ${ha.registry_stale ? '<p class="ha-warn">Registry unavailable. Room and integration labels may be out of date.</p>' : ''}
      ${ha.incidents.map(i => {
        const retry = i.entry_state === 'setup_retry';
        const problems = {invalid_json:'Invalid JSON response', connection:'Communication failed', authentication:'Sign-in failed'};
        const status = retry ? (problems[i.problem] || 'Setup incomplete')+' · HA retries automatically' :
          i.entry_state === 'loaded' ? 'Integration loaded' : haLabel(i.entry_state || '');
        return `<details class="ha-issue"><summary data-key="${esc(i.integration + '/' + i.entry_state + '/' + (i.problem || ''))}">
          <strong>${esc(labels[i.integration] || haLabel(i.integration))}</strong>
          <small class="${retry ? 'ha-warn' : ''}">${esc(status)}</small>
          <b class="num">${i.affected.length}</b>
          <span class="ha-meter" aria-hidden="true"><i style="width:${100*i.affected.length/total}%"></i></span></summary>
          ${retry ? '<p class="ha-hint">Home Assistant will try again. The count shows affected entities, not attempts.</p>' : ''}
          ${i.link ? `<a href="${esc(i.link)}" class="ha-link" target="_blank" rel="noopener noreferrer">Manage in Home Assistant ↗</a>` : ''}
          ${i.affected.map(d => `<div class="ha-row"><span class="ha-name">${esc(haName(d))}<small>${esc(d.entity_id)}</small></span>
            <small>${esc(haLabel(d.state))}${d.last_changed ? ' · ' + esc(new Date(d.last_changed).toLocaleString()) : ''}</small></div>`).join('')}</details>`;
      }).join('')}`;
  }

  function renderHA() {
    if (!ha) return;
    const el = $('#ha-' + state.view);
    if (!el) return;
    el.hidden = false;
    const html = state.view === 'overview' ? haOverview() : state.view === 'systems' ? haSystems() :
      haRoomCards(true) || (state.rooms.length ? '' : '<p class="empty-note">No matching rooms.</p>');
    const open = [...el.querySelectorAll('details[open]')].map(d => d.querySelector('summary').dataset.key || d.querySelector('summary').textContent);
    const focus = el.contains(document.activeElement) ? document.activeElement.dataset.a : '';
    const top = window.scrollY;
    el.innerHTML = html;
    for (const d of el.querySelectorAll('details')) d.open = open.includes(d.querySelector('summary').dataset.key || d.querySelector('summary').textContent);
    if (focus) el.querySelector(`[data-a="${CSS.escape(focus)}"]`)?.focus({preventScroll:true});
    if (open.length) window.scrollTo(0,top);
  }

  async function refreshHA() {
    if (haLoading || !state.inv?.ha?.configured || document.hidden || !$('#auth-card').hidden) return;
    haLoading = true;
    try {
      ha = await apiJSON('/api/ha');
      devicesByID = new Map(ha.devices.map(d => [d.entity_id, d]));
      haFailed = false;
      for (const [id,pending] of haPending) {
        const device = haDevice(id);
        if (device?.state === pending.target) {
          haPending.delete(id);
          toast(haName(device)+' · '+haLabel(device.state));
        } else if (Date.now() >= pending.until) {
          haPending.delete(id);
          toast('State not confirmed for '+(device ? haName(device) : id),true);
        }
      }
    } catch {
      haFailed = true;
      if (!ha) {
        $('#ha-overview').hidden = false;
        $('#ha-overview').textContent = 'Home Assistant unavailable. Retrying…';
      }
    } finally {
      haLoading = false;
      planner.updateScenes();
      if (ha && $('#auth-card').hidden) {
        rLede();
        $('#nav-rooms-cnt').textContent = haRooms().length + state.rooms.length;
        renderHA();
      }
    }
  }

  async function haAction(action,id) {
    const d = haDevice(id);
    if (!d || haStale() || !d.actions?.includes(action) || haPending.has(id)) return;
    const service = {cover:'garage',lock:'locks'}[haDomain(d)] || 'ha';
    if (service !== 'ha' || action === 'run') {
      const msg = action === 'run' ? 'This can operate multiple devices, including doors.' : 'Check that the area is clear.';
      const accepted = await planner.ask({heading:haName(d), detail:msg,
        note:`${id} · ${haLabel(d.state)}`, action:haLabel(action), icon:action === 'run' ? 'run' : haDomain(d)});
      if (!accepted) return;
      const latest = haDevice(id);
      if (haStale() || !latest?.actions?.includes(action) || latest.state !== d.state || haPending.has(id)) {
        toast('Device state changed. Check it before trying again.',true);
        return;
      }
    }
    const args = [service,action,id];
    if (service !== 'ha') args.push('--confirm');
    const target = {open:'open',close:'closed',lock:'locked',unlock:'unlocked'}[action] || action;
    haPending.set(id,{target,until:Date.now()+45000});
    renderHA();
    try {
      await hctlExec(args);
      if (action === 'run') {
        haPending.delete(id);
        toast('Accepted · '+haName(d));
      }
    } catch { haPending.delete(id); }
    renderHA();
    setTimeout(refreshHA,2200);
  }

  /* ---------- UI Helpers ---------- */
  const sw = (on, act, label) => `<button class="sw" role="switch" aria-checked="${!!on}" aria-label="${esc(label)}" data-a="${esc(act)}"></button>`;
  const stepper = (act, val, compact = false, display = null) => `<div class="stepper${compact ? ' compact' : ''}"><button data-a="${esc(act)}|-1" aria-label="Lower">−</button><span class="num${display ? ' dim' : ''}">${esc(display ?? (val + '°'))}</span><button data-a="${esc(act)}|1" aria-label="Raise">+</button></div>`;
  function zoneDisplay(z) {
    const isCool = z.season === 'cooling';
    const sch = zoneScheduleInfo(z);
    const daySp = Math.round(isCool ? (z.cool_setpoint ?? z.setpoint) : (z.heat_setpoint ?? z.setpoint));
    const curSp = Math.round(z.setpoint);
    const setback = sch.on && !z.active && (isCool ? (daySp && curSp > daySp) : (daySp && curSp < daySp));
    return { isCool, sch, daySp, curSp, setback };
  }
  const fmtVal = (kind, v) => {
    if (v == null) return '—';
    if (kind === 'shade') return v === 0 ? 'Closed' : v === 100 ? 'Open' : v + '%';
    if (kind === 'light') return v === 0 ? 'Off' : v + '%';
    return String(v);
  };
  function slider(cmdType, targetSlug, label, val, kind = 'light') {
    const num = val == null ? 0 : Math.max(0, Math.min(100, Math.round(val)));
    return `<label class="row"><span title="${esc(label)}">${esc(label)}</span>` +
      `<input type="range" class="sl${kind === 'shade' ? ' shade' : ''}" min="0" max="100" value="${num}" style="--v:${num}%" data-sl="${esc(cmdType)}" data-slug="${esc(targetSlug)}" data-kind="${esc(kind)}">` +
      `<output class="num">${fmtVal(kind, val)}</output></label>`;
  }

  /* ---------- Top Header & Lede ---------- */
  function rHeader() {
    const house = state.info?.house_name || 'Home';
    document.title = `hctl — ${house}`;
    $('#house-name').textContent = house;
    const project = state.inv?.lutron?.project;
    $('#eyebrow').textContent = project ? `${project} · ${house}` : `hctl · ${house}`;

    const peers = state.info?.peers || [];
    $('#houses').innerHTML = peers.length
      ? `<a class="on" href="/">${esc(house)}</a>` + peers.map(p => `<a href="${esc(p.url)}">${esc(p.name)}</a>`).join('')
      : `<span class="seg-cur">${esc(house)}</span>`;

    $('#nav-rooms-cnt').textContent = (state.rooms.length + haRooms().length) || '';
    $('#view-nav [data-a="view|cameras"]').hidden = !!state.inv?.ha?.configured && !state.cams.length;
    $('#view-nav [data-a="view|scenes"]').hidden = !state.inv?.ha?.configured;
    $('#nav-cams-cnt').textContent = state.cams.length ? String(state.cams.length) : '';
    $('#view-nav').querySelectorAll('button').forEach(b => {
      const on = b.dataset.a === `view|${state.view}`;
      b.classList.toggle('on', on);
      b.setAttribute('aria-selected', on);
    });

    const air = state.pool?.air_temp;
    if (air && air !== '--') {
      $('#outside').textContent = `${air}°${state.pool.temp_unit || 'F'}`;
      $('#outside-wrap').hidden = false;
    }

    const rEl = $('#routines');
    if (state.routines.length || state.rooms.length || state.inv?.ha?.configured) {
      rEl.hidden = false;
      rEl.innerHTML = state.routines.map(r =>
        `<button class="key${state.runningRoutine === r.slug ? ' on' : ''}" data-a="routine|${esc(r.slug)}"${state.runningRoutine ? ' disabled' : ''}><i></i>${esc(r.name)}</button>`
      ).join('') +
        (state.rooms.length ? '<button class="key subtle" data-a="capture-routine" title="Save current room lights as a routine">+ Capture</button>' : '') +
        (state.inv?.ha?.configured ? '<button class="key subtle" data-plan="capture">+ Scene</button>' : '');
    } else {
      rEl.hidden = true;
    }
    rLede();
  }

  function rLede() {
    const bits = [];
    if (state.lightsSynced) {
      const on = Object.entries(state.levels).filter(([k, v]) => v > 0 && !/\/shade/i.test(k)).length;
      bits.push(on ? `${on} lights on` : 'all lights off');
    }
    if (ha) {
      const lights = haDevices('light');
      if (haStale()) bits.push('Home Assistant connection lost');
      else {
        if (lights.length) bits.push(lights.filter(d => d.state === 'on').length + ' lights on');
        const open = haDevices('cover').filter(d => d.state === 'open').length;
        const unlocked = haDevices('lock').filter(d => d.state === 'unlocked').length;
        if (open) bits.push(open + (open === 1 ? ' garage door open' : ' garage doors open'));
        if (unlocked) bits.push(unlocked + (unlocked === 1 ? ' lock unlocked' : ' locks unlocked'));
      }
    }
    const locks = state.doors.filter(d => d.kind === 'lock');
    if (locks.length) {
      const unlocked = locks.filter(l => l.status !== 'locked').length;
      bits.push(unlocked ? `${unlocked} lock open` : 'locks secure');
    }
    if (state.pool?.spa_pump && state.pool.spa_temp) bits.push(`spa ${state.pool.spa_temp}°`);
    else if (state.pool?.pool_temp) bits.push(`pool ${state.pool.pool_temp}°`);
    if (state.climate?.zones?.length) bits.push(`${state.climate.zones.filter(z => z.on).length} climate zones`);
    $('#lede').textContent = bits.length ? bits.join(' · ') : 'Ready.';
  }

  /* ---------- Overview: Arrival & Pool ---------- */
  function rDoors() {
    const el = $('#doors');
    if (!el) return;
    const primary = state.doors.filter(d => d.primary);
    const secondary = state.doors.filter(d => !d.primary);

    const primaryHTML = primary.map(d => {
      const isLock = d.kind === 'lock';
      const unlocked = isLock && d.status !== 'locked';
      const verb = isLock ? (unlocked ? 'lock' : 'unlock') : 'open';
      const btnLabel = isLock ? (unlocked ? 'Lock' : 'Unlock') : 'Trigger';
      const sub = isLock
        ? `${titleize(d.status || 'unknown')}${d.battery != null ? ` · ${d.battery}%` : ''}`
        : 'Lutron CCO';
      const armed = state.armId === d.id;
      return `<div class="door${unlocked ? ' open' : ''}">
        <div><b>${esc(d.name)}</b><small><i class="dot${unlocked ? ' heat' : ''}"></i>${esc(sub)}</small></div>
        ${armed
          ? `<div class="guard"><button class="btn ghost sm" data-a="disarm">Cancel</button><button class="btn confirm sm" data-a="confirm|${esc(d.id)}">Confirm ${verb}</button></div>`
          : `<button class="btn sm" data-a="arm|${esc(d.id)}">${btnLabel}</button>`}
      </div>`;
    }).join('');

    const secHTML = secondary.length ? `<div class="secondary-doors">
      <span class="lbl">Doors &amp; Roof</span>
      <div class="chips">${secondary.map(d => {
        const armed = state.armId === d.id;
        return armed
          ? `<button class="chip confirm" data-a="confirm|${esc(d.id)}">Confirm ${esc(d.name)}</button>`
          : `<button class="chip" data-a="arm|${esc(d.id)}">${esc(d.name)}</button>`;
      }).join('')}</div>
    </div>` : '';

    el.innerHTML = `<div class="doors-col"><div>${primaryHTML}</div>${secHTML}</div>`;
  }

  function updateCamHUD() {
    const curCam = state.cams.find(c => c.id === state.camId) || state.cams[0];
    if (!curCam) return;
    const isNest = curCam.source === 'nest';
    const top = $('#cam-hud-top'), bot = $('#cam-hud-bot'), ref = $('#cam-refresh'), vid = $('#nest-video'), offEl = $('#cam-off');
    if (top) top.innerHTML = `<i class="dot${state.nestOff ? ' off' : ''}"></i>${state.nestOff ? 'OFF · ' : state.camLoading ? 'CONNECTING · ' : 'LIVE · '}${esc(curCam.name)}`;
    if (bot) bot.textContent = isNest
      ? (state.nestOff ? 'Turned off' : state.nestPlaying ? 'WebRTC · Live' : (state.camLoading ? 'Connecting…' : 'Tap refresh'))
      : (state.camTS ? state.camTS.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' }) : 'Tap refresh');
    if (ref) ref.classList.toggle('spin', state.camLoading);
    if (vid) vid.classList.toggle('loaded', !!state.nestPlaying);
    if (offEl) offEl.hidden = !state.nestOff;
  }

  function rArrival() {
    const sec = $('#ov-arrival');
    if (!state.cams.length && !state.doors.length) { sec.hidden = true; return; }
    sec.hidden = false;

    const curCam = state.cams.find(c => c.id === state.camId) || state.cams[0];
    const isNest = curCam?.source === 'nest';
    const tsStr = isNest
      ? (state.nestOff ? 'Turned off' : state.nestPlaying ? 'WebRTC · Live' : (state.camLoading ? 'Connecting…' : 'Tap refresh'))
      : (state.camTS ? state.camTS.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' }) : 'Tap refresh');
    const quickCams = state.cams.filter(c => c.source === 'ring' || GATE_CAM_RE.test(c.slug)).slice(0, 4);
    if (curCam && !quickCams.some(c => c.id === curCam.id)) quickCams.push(curCam);

    const camHTML = curCam ? `<div class="camcol">
      <div class="cambar">
        <div class="seg">${quickCams.map(c => `<button class="${c.id === curCam.id ? 'on' : ''}" data-a="cam|view|${esc(c.id)}">${esc(c.name.replace(/\s+camera$/i, ''))}</button>`).join('')}</div>
      </div>
      <div class="view" id="view">
        ${twilightSVG()}
        ${!isNest && state.camURL ? `<img class="snap loaded" src="${state.camURL}" alt="${esc(curCam.name)}">` : ''}
        ${isNest ? `<video class="stream${state.nestPlaying ? ' loaded' : ''}" id="nest-video" autoplay playsinline muted></video>` : ''}
        <div class="cam-off" id="cam-off"${state.nestOff ? '' : ' hidden'}><em>Camera off</em><small>${esc(curCam.name)} · turned off</small></div>
        <div class="hud t" id="cam-hud-top"><i class="dot${state.nestOff ? ' off' : ''}"></i>${state.nestOff ? 'OFF · ' : state.camLoading ? 'CONNECTING · ' : 'LIVE · '}${esc(curCam.name)}</div>
        <div class="hud b num" id="cam-hud-bot">${esc(tsStr)}</div>
        <button class="refresh${state.camLoading ? ' spin' : ''}" id="cam-refresh" data-a="cam|refresh" aria-label="Refresh camera">${ico('<path d="M20 12a8 8 0 1 1-2.6-5.9"/><path d="M20 4v5h-5"/>')}</button>
      </div>
    </div>` : '';

    sec.innerHTML = `<header class="sh">
      <div class="sh-left"><h2>Arrival &amp; Access</h2></div>
      <span class="sub">${state.cams.length > 1 ? `<button class="btn sm" data-a="view|cameras">All ${state.cams.length} cameras →</button>` : ''}</span>
    </header>
    <div class="access${curCam ? '' : ' no-cam'}">${camHTML}<div id="doors"></div></div>`;
    rDoors();

    if (isNest && state.nestStream) {
      const vid = $('#nest-video');
      if (vid && vid.srcObject !== state.nestStream) { vid.srcObject = state.nestStream; vid.play().catch(() => {}); }
    }
  }

  function poolCardHTML(showHeader = true) {
    const p = state.pool;
    const unit = p?.temp_unit || 'F';
    const subBits = [];
    if (p?.air_temp) subBits.push(`Air ${p.air_temp}°${unit}`);
    if (p?.status && p.status.toLowerCase() !== 'online') subBits.push(p.status);
    if (!subBits.length) subBits.push('Jandy');
    const hdr = showHeader ? `<header class="sh"><div class="sh-left"><h2>Pool &amp; Spa</h2></div><span class="sub num">${esc(subBits.join(' · '))}</span></header>` : '';
    if (!p) return hdr + `<p class="empty-note">Loading pool telemetry…</p>`;
    const poolTemp = p.pool_temp && p.pool_temp !== '' ? `${p.pool_temp}°` : '—';
    const spaTemp = p.spa_temp && p.spa_temp !== '' ? `${p.spa_temp}°` : (p.spa_pump && p.spa_set_point ? `${p.spa_set_point}°` : '—');
    const poolHeat = p.pool_heater && p.pool_heater !== 'off';
    const spaHeat = p.spa_heater && p.spa_heater !== 'off';
    const poolSt = p.pool_pump ? (poolHeat ? p.pool_heater : 'On') : 'Off';
    const spaSt = p.spa_pump ? (spaHeat ? p.spa_heater : 'On') : (spaHeat ? p.spa_heater : 'Idle');
    const switches = [
      ...(p.lights || []).map(l => ({ kind: 'light', slug: l.slug, label: l.label, on: !!l.on })),
      ...(p.auxes || []).filter(a => a.on || !/^(aux\s*\d+|extra aux)$/i.test(a.label)).map(a => ({ kind: 'aux', slug: a.slug, label: a.label, on: !!a.on })),
    ];
    const bodyTile = (kind, label, temp, st, pumpOn, heatOn, sp) => `
      <div class="tile">
        <div class="tile-head">
          <span class="lbl">${label}</span>
          <small><i class="dot${heatOn ? ' heat' : pumpOn ? '' : ' off'}"></i>${esc(st)}</small>
        </div>
        <div class="tile-main">
          <div class="big num">${esc(temp)}</div>
          ${stepper('ptemp|' + kind, sp, true)}
        </div>
        <div class="tile-pills">
          <button class="chip sm${pumpOn ? ' on' : ''}" data-a="ppump|${kind}">Pump</button>
          <button class="chip sm${heatOn ? ' on' : ''}" data-a="pheater|${kind}">Heater</button>
        </div>
      </div>`;
    return hdr + `
      <div class="temps">
        ${bodyTile('pool', 'Pool', poolTemp, poolSt, !!p.pool_pump, !!poolHeat, p.pool_set_point || '84')}
        ${bodyTile('spa', 'Spa', spaTemp, spaSt, !!p.spa_pump, !!spaHeat, p.spa_set_point || '102')}
      </div>
      ${switches.length ? `<div class="pool-switches">${switches.map(s => `<div class="pool-sw"><span>${esc(s.label)}</span>${sw(s.on, `psw|${s.kind}|${s.slug}`, s.label)}</div>`).join('')}</div>` : ''}
      ${(p.onetouch || []).length ? `<div class="chips pool-scenes">${p.onetouch.map(sc => `<button class="chip sm${sc.on ? ' on' : ''}" data-a="pscene|${esc(sc.slug)}">${esc(sc.label)}</button>`).join('')}</div>` : ''}
    `;
  }

  function rPool() {
    const ov = $('#ov-pool');
    if (!state.inv?.pool?.configured) { ov.hidden = true; return; }
    ov.hidden = false;
    ov.innerHTML = poolCardHTML(true);
    const sys = $('#sys-pool');
    if (sys) sys.innerHTML = poolCardHTML(true);
  }

  function persistPrefs() {
    saveList(ORDER_KEY, state.roomOrder);
    saveSet(FAV_KEY, state.favRooms);
    saveSet(PIN_CAMS_KEY, state.pinCams);
    apiJSON('/api/ui/prefs', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        room_order: state.roomOrder,
        fav_rooms: [...state.favRooms],
        pin_cams: [...state.pinCams],
      }),
    }).catch(() => {});
  }

  function sortRoomsByOrder(list, fallbackOrder = null) {
    const idxMap = new Map(state.roomOrder.map((k, i) => [k, i]));
    return [...list].sort((a, b) => {
      const ia = idxMap.has(a.key) ? idxMap.get(a.key) : 9999;
      const ib = idxMap.has(b.key) ? idxMap.get(b.key) : 9999;
      if (ia !== ib) return ia - ib;
      if (fallbackOrder) {
        const fa = fallbackOrder.indexOf(a.favKey), fb = fallbackOrder.indexOf(b.favKey);
        if (fa !== -1 || fb !== -1) return (fa === -1 ? 99 : fa) - (fb === -1 ? 99 : fb);
      }
      return a.name.localeCompare(b.name);
    });
  }

  function findRoomAwair(favKey) {
    if (!state.awair?.length) return null;
    return state.awair.find(a => a.online && (slug(a.room) === favKey || slug(a.name) === favKey)) || null;
  }
  function findRoomKEF(favKey) {
    if (!state.kef?.length) return null;
    return state.kef.find(k => slug(k.room) === favKey || slug(k.name) === favKey) || null;
  }

  /* ---------- Unified Room Card Renderer ---------- */
  function renderRoomCard(r) {
    const isFav = state.favRooms.has(r.favKey);
    const z = findClimateZone(r.favKey);
    const aq = findRoomAwair(r.favKey);
    const sp = findRoomSpeaker(r.favKey);
    const kefSp = findRoomKEF(r.favKey);
    const isTheater = state.c4Room && (r.favKey === state.c4Room.slug || r.favKey === 'cinema' || r.favKey === 'theater');

    const lightsOn = r.lights.filter(ls => (state.levels[ls] || 0) > 0).length;
    const metaBits = [r.floor];
    if (r.lights.length) metaBits.push(lightsOn ? `${lightsOn} on` : 'Lights off');
    if (r.shades.length) metaBits.push(`${r.shades.length} ${r.shades.length === 1 ? 'shade' : 'shades'}`);

    let climateHTML = '';
    if (z) {
      const { isCool, sch, daySp, curSp, setback } = zoneDisplay(z);
      const active = z.on && !setback && (isCool ? z.temperature > z.setpoint + 0.3 : z.temperature < z.setpoint - 0.3);
      const dotCls = (!z.on || setback) ? 'off' : active ? (isCool ? 'cool' : 'heat') : '';
      const schedExtra = setback ? ` · day ${daySp}°` : (sch.on ? '' : ' · paused');
      const schedRow = sch.hasSched
        ? `<div class="room-sched-row">
            <span class="sched-tag${sch.on ? ' on' : ''}">Schedule: <b>${esc(sch.name)}</b>${esc(schedExtra)}</span>
            <div class="room-sched-acts">
              <button class="sched-btn off" data-a="mgraph|${esc(z.slug)}" title="Analyze climate history">Graph</button>
              <button class="sched-btn${sch.on ? ' off' : ''}" data-a="msched|${esc(z.slug)}|${sch.on ? 'off' : 'on'}">${sch.on ? 'Pause' : 'Resume'}</button>
            </div>
          </div>`
        : `<div class="room-sched-row">
            <span class="sched-tag">Schedule: <b>Manual</b></span>
            <button class="sched-btn off" data-a="mgraph|${esc(z.slug)}" title="Analyze climate history">Graph</button>
          </div>`;
      climateHTML = `<div class="room-climate">
        <div class="room-climate-top">
          <div class="room-climate-info">
            <i class="dot ${dotCls}"></i>
            <span class="num cur">${Number(z.temperature).toFixed(1)}°</span>
            <small>${z.humidity ? `${Math.round(z.humidity)}%` : (setback ? 'Setback' : active ? (isCool ? 'Cooling' : 'Heating') : 'Holding')}</small>
          </div>
          ${stepper('mtemp|' + z.slug, setback ? daySp : curSp, true, setback ? 'Off' : null)}
        </div>
        ${schedRow}
      </div>`;
    }

    let aqHTML = '';
    if (aq) {
      const aqCls = aq.score >= 80 ? 'good' : aq.score >= 60 ? 'warn' : 'bad';
      aqHTML = `<div class="room-aq">
        <span class="aq-score"><i class="dot ${aqCls}"></i><b>AQ ${aq.score}</b></span>
        <span class="aq-metrics num">CO₂ ${aq.co2} · VOC ${aq.voc} · PM2.5 ${aq.pm25}</span>
      </div>`;
    }

    let mediaHTML = '';
    if (isTheater) {
      const st = state.c4Status || { power: false, volume: 50, muted: false };
      const pairedAtv = (state.inv?.atv?.devices || []).find(d => d.paired && /cinema|theater/i.test(d.slug + d.name)) || (state.inv?.atv?.devices || []).find(d => d.paired);
      const atvRow = pairedAtv ? `<div class="chips">${[['toggle', 'Play / Pause'], ['menu', 'Menu'], ['home', 'Home'], ['select', 'Select']].map(([cmd, lbl]) =>
        `<button class="chip sm" data-a="atv|${esc(pairedAtv.slug)}|${cmd}">${lbl}</button>`
      ).join('')}</div>` : '';
      mediaHTML = `<div class="room-media">
        <div class="room-media-bar">
          <span class="lbl">Theater · Control4</span>
          <div class="seg">
            <button class="${st.power ? 'on' : ''}" data-a="c4src|${esc(state.c4Room.slug)}|${esc(state.c4SourceSlug)}">Apple TV</button>
            <button class="${!st.power ? 'on' : ''}" data-a="c4off|${esc(state.c4Room.slug)}">Off</button>
          </div>
          <button class="chip sm${st.muted ? ' on' : ''}" data-a="c4mute|${esc(state.c4Room.slug)}">Mute</button>
        </div>
        ${slider('c4-vol', state.c4Room.slug, 'Theater Vol', st.volume, 'vol')}
        ${atvRow}
      </div>`;
    } else if (sp) {
      const bySlug = Object.fromEntries(state.speakers.map(s => [s.slug, s]));
      const grp = speakerGroupInfo(sp);
      const ctrlSp = grp.role === 'follower' ? (bySlug[grp.leader.slug] || sp) : sp;
      const playing = ctrlSp.status?.state === 'play';
      const stLabel = s => s === 'play' ? 'Playing' : s === 'pause' ? 'Paused' : 'Idle';
      const playIcon = ico(playing ? '<path d="M8 5v14M16 5v14"/>' : '<path d="M8 5l11 7-11 7z" fill="currentColor"/>');
      const subTxt = grp.role === 'leader'
        ? `${stLabel(sp.status?.state)} · +${grp.followerSlugs.length} grouped`
        : grp.role === 'follower'
          ? `${stLabel(ctrlSp.status?.state)} · via ${grp.leader.name}`
          : `${stLabel(sp.status?.state)} · WiiM`;

      let groupChips = '';
      if (grp.role === 'leader') {
        const fSet = new Set(grp.followerSlugs);
        const cands = [...grp.followerSlugs];
        for (const s of state.speakers) {
          if (s.slug === sp.slug || cands.includes(s.slug)) continue;
          if (cands.length < 4 && s.slug.startsWith(sp.slug.split('-')[0])) cands.push(s.slug);
        }
        groupChips = `<div class="chips">${cands.map(s => {
          const item = bySlug[s];
          const inG = fSet.has(s);
          return `<button class="chip sm${inG ? ' on' : ''}" data-a="wmem|${esc(sp.slug)}|${esc(s)}|${inG ? '0' : '1'}">${inG ? '' : '+ '}${esc(item ? item.name : titleize(s))}</button>`;
        }).join('')}</div>`;
      }
      const presets = ctrlSp.status?.presets || [];
      const presetChips = presets.length
        ? `<div class="chips">${presets.slice(0, 4).map(pr => `<button class="chip sm" data-a="wpreset|${esc(ctrlSp.slug)}|${pr.number}">♪ ${esc(pr.name)}</button>`).join('')}</div>`
        : '';

      mediaHTML = `<div class="room-media">
        <div class="room-music-hd">
          <button class="play sm" data-a="wplay|${esc(ctrlSp.slug)}" aria-label="${playing ? 'Pause' : 'Play'}">${playIcon}</button>
          <div class="grow">
            <b>${esc(sp.name)}</b>
            <small>${esc(subTxt)}</small>
          </div>
          ${grp.role === 'follower' ? `<button class="mini-btn" data-a="wmem|${esc(grp.leader.slug)}|${esc(sp.slug)}|0" title="Leave group">Ungroup</button>` : ''}
        </div>
        ${slider('wiim-vol', sp.slug, grp.role === 'leader' ? 'Group vol' : 'Volume', sp.status?.volume ?? 0, 'vol')}
        ${presetChips}
        ${groupChips}
      </div>`;
    }

    if (kefSp) {
      const isOn = kefSp.power === 'on';
      const kefSources = [['usb', 'USB'], ['wifi', 'Wi-Fi'], ['bluetooth', 'BT'], ['tv', 'TV'], ['optical', 'Opt']];
      mediaHTML += `<div class="room-media">
        <div class="room-media-bar">
          <span class="lbl">${esc(kefSp.name)} · KEF</span>
          <div class="seg">
            <button class="${isOn ? 'on' : ''}" data-a="kefpwr|${esc(kefSp.slug)}|on">On</button>
            <button class="${!isOn ? 'on' : ''}" data-a="kefpwr|${esc(kefSp.slug)}|off">Off</button>
          </div>
          <button class="chip sm${kefSp.muted ? ' on' : ''}" data-a="kefmute|${esc(kefSp.slug)}">${kefSp.muted ? 'Muted' : 'Mute'}</button>
        </div>
        ${slider('kef-vol', kefSp.slug, 'Volume', kefSp.volume ?? 0, 'vol')}
        <div class="chips">${kefSources.map(([src, lbl]) =>
          `<button class="chip sm${kefSp.source === src && isOn ? ' on' : ''}" data-a="kefsrc|${esc(kefSp.slug)}|${src}">${lbl}</button>`
        ).join('')}</div>
      </div>`;
    }

    const shadeActs = r.shades.length >= 2
      ? `<button class="mini-btn" data-a="room-shades|open|${esc(r.lutronSlug)}" title="Open all shades">↑</button><button class="mini-btn" data-a="room-shades|close|${esc(r.lutronSlug)}" title="Close all shades">↓</button>`
      : '';
    const lightAct = r.lights.length
      ? (lightsOn > 0
          ? `<button class="mini-btn" data-a="room-off|${esc(r.lutronSlug)}">Off</button>`
          : `<button class="mini-btn" data-a="room-on|${esc(r.lutronSlug)}">On</button>`)
      : '';

    return `<article class="room-card" data-room-key="${esc(r.key)}">
      <div class="room-top" draggable="true" title="Drag to reorder">
        <div class="room-title">
          <div class="room-title-row"><span class="grip" aria-hidden="true">⋮⋮</span><h3>${esc(r.name)}</h3></div>
          <div class="room-meta">${esc(metaBits.join(' · '))}</div>
        </div>
        <div class="room-actions">
          ${shadeActs}
          ${lightAct}
          <button class="star${isFav ? ' on' : ''}" data-a="fav|${esc(r.favKey)}" title="${isFav ? 'Unpin from Overview' : 'Pin to Overview'}" aria-label="Pin room">${isFav ? '★' : '☆'}</button>
        </div>
      </div>
      ${climateHTML}
      ${aqHTML}
      <div class="room-loads">
        ${r.lights.map(ls => slider('lutron-light', ls, prettyLoadName(ls), state.levels[ls], 'light')).join('')}
        ${r.shades.map(ss => slider('lutron-shade', ss, prettyLoadName(ss), state.levels[ss], 'shade')).join('')}
      </div>
      ${mediaHTML}
    </article>`;
  }

  function rOverviewRooms() {
    const wrap = $('#ov-rooms-wrap');
    if (!state.rooms.length) { wrap.hidden = true; return; }
    wrap.hidden = false;
    const syncBtn = $('#btn-sync-lights');
    if (syncBtn) { syncBtn.disabled = state.lightsSyncing; syncBtn.textContent = state.lightsSyncing ? 'Syncing…' : 'Sync lights'; }

    let favs = state.rooms.filter(r => state.favRooms.has(r.favKey));
    if (!favs.length) favs = state.rooms.slice(0, 6);
    favs = sortRoomsByOrder(favs, DEFAULT_FAVS);
    $('#ov-rooms').innerHTML = favs.map(renderRoomCard).join('');
  }

  function rOverviewAudio() {}

  /* ---------- VIEW 2: ALL ROOMS ---------- */
  function rRoomsView() {
    const el = $('#view-rooms');
    if (state.view !== 'rooms') { el.hidden = true; return; }
    el.hidden = false;

    if (!state.rooms.length && state.inv?.ha?.configured) {
      el.innerHTML = `<div class="subhead"><div><span class="lbl">Home Assistant</span><h1>Rooms</h1></div>
        <input type="search" class="search" id="room-search" placeholder="Search rooms or devices…" value="${esc(state.roomQuery)}" aria-label="Search rooms or devices"></div>
        <div class="room-grid" id="ha-rooms"></div>`;
      renderHA();
      return;
    }
    const tabs = [['all', `All (${state.rooms.length})`], ['fav', `Pinned (${state.favRooms.size})`], ...state.floors.map(f => [f, f])];
    const q = state.roomQuery.trim().toLowerCase();
    const visible = sortRoomsByOrder(state.rooms.filter(r => {
      if (q) return r.name.toLowerCase().includes(q) || r.lutronSlug.includes(q) || r.floor.toLowerCase().includes(q);
      if (state.roomFloor === 'all') return true;
      if (state.roomFloor === 'fav') return state.favRooms.has(r.favKey);
      return r.floor === state.roomFloor;
    }));

    el.innerHTML = `
      <div class="subhead">
        <div>
          <span class="lbl">Unified Spaces · Lights, Shades, Climate &amp; Audio</span>
          <h1>Rooms</h1>
          <p class="lede">${state.rooms.length} rooms · star any room to feature it on Overview</p>
        </div>
        <div class="block-acts">
          <button class="btn" data-a="sync-lights"${state.lightsSyncing ? ' disabled' : ''}>${state.lightsSyncing ? 'Syncing…' : 'Sync live levels'}</button>
        </div>
      </div>
      <div class="toolbar">
        <div class="seg">${tabs.map(([k, n]) => `<button class="${!q && state.roomFloor === k ? 'on' : ''}" data-a="rfloor|${esc(k)}">${esc(n)}</button>`).join('')}</div>
        <input type="search" class="search" id="room-search" placeholder="Search rooms…" value="${esc(state.roomQuery)}" aria-label="Search rooms">
      </div>
      <div class="room-grid" id="ha-rooms" hidden></div>
      <div class="room-grid">${visible.length ? visible.map(renderRoomCard).join('') : `<p class="empty-note">No rooms match “${esc(state.roomQuery)}”.</p>`}</div>
    `;
    renderHA();
  }

  /* ---------- VIEW 3: CAMERAS WALL ---------- */
  function filteredWallCams() {
    let list = [...state.cams];
    if (state.wallFilter === 'gate') list = list.filter(c => c.source === 'ring' || GATE_CAM_RE.test(c.slug));
    else if (state.wallFilter === 'named') {
      const named = list.filter(c => c.source === 'ring' || !GENERIC_CAM_RE.test(c.slug));
      if (named.length) list = named;
    }
    list.sort((a, b) => {
      const ra = a.source === 'ring' ? 0 : GATE_CAM_RE.test(a.slug) ? 1 : 2;
      const rb = b.source === 'ring' ? 0 : GATE_CAM_RE.test(b.slug) ? 1 : 2;
      if (ra !== rb) return ra - rb;
      return a.name.localeCompare(b.name);
    });
    return list;
  }

  function stopWallTile(camId) {
    const entry = state.wallPeers.get(camId);
    if (!entry) return;
    state.wallPeers.delete(camId);
    if (entry.retryTimer) clearTimeout(entry.retryTimer);
    if (entry.session) clearInterval(entry.session.timer);
    if (entry.pc) { try { entry.pc.close(); } catch {} }
    if (entry.blobURL) URL.revokeObjectURL(entry.blobURL);
  }
  function stopWallStreams() {
    state.wallGen++;
    if (state.wallObserver) { state.wallObserver.disconnect(); state.wallObserver = null; }
    for (const id of [...state.wallPeers.keys()]) stopWallTile(id);
    closeSpotlight();
  }

  let wallLaunchSeq = 0;
  function launchWallTile(cam, forceLive = false) {
    const gen = state.wallGen;
    const isNest = cam.source === 'nest';
    if (isNest && !forceLive && (Date.now() - (state.offCams.get(cam.slug) || 0)) < 10 * 60 * 1000) {
      state.wallPeers.set(cam.id, { off: true });
      setWallTileState(cam.id, 'off', 'Turned off');
      return;
    }
    if (isNest && !forceLive && !state.pinCams.has(cam.slug)) {
      loadCachedWallThumb(cam);
      return;
    }
    const idx = isNest ? wallLaunchSeq++ : 0;
    const delay = isNest ? (Math.floor(idx / 4) * 1800 + (idx % 4) * 150) : 0;
    setTimeout(() => { if (state.wallGen === gen && state.view === 'cameras') connectWallTile(cam); }, delay);
  }

  async function loadCachedWallThumb(cam) {
    const tile = document.querySelector(`.wall-tile[data-cam="${CSS.escape(cam.id)}"]`);
    if (!tile) return;
    if (state.nestSnaps[cam.slug]) {
      try {
        const res = await apiFetch(`/api/nest/cached?device=${encodeURIComponent(cam.slug)}`);
        if (res.ok) {
          const blob = await res.blob();
          const url = URL.createObjectURL(blob);
          state.wallPeers.set(cam.id, { blobURL: url, standby: true });
          const img = tile.querySelector('img.snap');
          if (img) { img.src = url; img.classList.add('loaded'); }
          const ts = new Date(state.nestSnaps[cam.slug]).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
          setWallTileState(cam.id, 'standby', `Cached ${ts} · tap for live`);
          return;
        }
      } catch {}
    }
    state.wallPeers.set(cam.id, { standby: true });
    setWallTileState(cam.id, 'standby', 'Tap to stream live');
  }

  function setWallTileState(camId, cls, label) {
    const tile = document.querySelector(`.wall-tile[data-cam="${CSS.escape(camId)}"]`);
    if (!tile) return;
    tile.classList.toggle('live', cls === 'live');
    tile.classList.toggle('off', cls === 'off');
    tile.classList.toggle('standby', cls === 'standby');
    tile.classList.toggle('err', cls === 'err');
    const st = tile.querySelector('.wall-status');
    if (st) st.textContent = label;
    const offEl = tile.querySelector('.cam-off');
    if (offEl) offEl.hidden = cls !== 'off';
    const sbEl = tile.querySelector('.cam-standby');
    if (sbEl) sbEl.hidden = cls !== 'standby' || !!tile.querySelector('img.snap.loaded');
  }

  async function connectWallTile(cam) {
    if (state.view !== 'cameras' || state.wallPeers.has(cam.id)) return;
    const tile = document.querySelector(`.wall-tile[data-cam="${CSS.escape(cam.id)}"]`);
    if (!tile) return;

    if (cam.source === 'ring') {
      const entry = { blobURL: null };
      state.wallPeers.set(cam.id, entry);
      setWallTileState(cam.id, '', 'Loading snapshot…');
      try {
        const res = await apiFetch(`/api/ring/snapshot?device=${encodeURIComponent(cam.slug)}`);
        if (!res.ok) throw new Error(`HTTP ${res.status}`);
        const blob = await res.blob();
        if (state.wallPeers.get(cam.id) !== entry) return;
        entry.blobURL = URL.createObjectURL(blob);
        const img = tile.querySelector('img.snap');
        if (img) { img.src = entry.blobURL; img.classList.add('loaded'); }
        const ts = new Date().toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' });
        setWallTileState(cam.id, 'live', `Snapshot · ${ts}`);
      } catch (e) { setWallTileState(cam.id, 'err', e.message); }
      return;
    }

    const pc = new RTCPeerConnection({ iceServers: [] });
    const remoteStream = new MediaStream();
    const entry = { pc, stream: remoteStream, session: null, playing: false };
    state.wallPeers.set(cam.id, entry);
    setWallTileState(cam.id, '', 'Connecting…');

    const vid = tile.querySelector('video.stream');
    if (vid) {
      vid.srcObject = remoteStream;
      vid.onloadeddata = vid.onplaying = () => {
        if (state.wallPeers.get(cam.id) !== entry) return;
        entry.playing = true;
        vid.classList.add('loaded');
        setWallTileState(cam.id, 'live', 'WebRTC · Live');
        if (state.spotlightId === cam.id) {
          const lbv = $('#lb-video');
          if (lbv && lbv.srcObject !== remoteStream) { lbv.srcObject = remoteStream; lbv.play().catch(() => {}); }
        }
      };
    }
    pc.ontrack = ev => {
      if (state.wallPeers.get(cam.id) !== entry) return;
      remoteStream.addTrack(ev.track);
      if (vid) vid.play().catch(() => {});
    };

    try {
      pc.addTransceiver('audio', { direction: 'recvonly' });
      pc.addTransceiver('video', { direction: 'recvonly' });
      pc.createDataChannel('dataSendChannel');
      const offer = await pc.createOffer();
      await pc.setLocalDescription(offer);
      const resp = await apiJSON('/api/nest/webrtc', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ device: cam.slug, offer_sdp: offer.sdp }),
      });
      if (state.wallPeers.get(cam.id) !== entry) return;
      await pc.setRemoteDescription({ type: 'answer', sdp: resp.answer_sdp });
      const timer = setInterval(() => {
        if (!entry.session) return;
        apiJSON('/api/nest/webrtc/extend', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ device: cam.slug, media_session_id: entry.session.media_session_id }),
        }).then(ext => { if (entry.session && ext.media_session_id) entry.session.media_session_id = ext.media_session_id; }).catch(() => {});
      }, 210000);
      entry.session = { device: cam.slug, media_session_id: resp.media_session_id, timer };
    } catch (e) {
      if (state.wallPeers.get(cam.id) !== entry) return;
      if (e.code === 'camera_off' || /not available for streaming|turned off/i.test(e.message || '')) {
        state.offCams.set(cam.slug, Date.now()); saveOffCams(); entry.off = true;
        setWallTileState(cam.id, 'off', 'Turned off');
      } else if (e.code === 'rate_limited' || e.status === 429) {
        const gen = state.wallGen;
        try { entry.pc?.close(); } catch {}
        setWallTileState(cam.id, '', 'Waiting for quota…');
        entry.retryTimer = setTimeout(() => {
          if (state.wallGen !== gen || state.view !== 'cameras') return;
          stopWallTile(cam.id); connectWallTile(cam);
        }, 15000 + Math.floor(Math.random() * 5000));
      } else {
        setWallTileState(cam.id, 'err', e.message || 'Unavailable');
      }
    }
  }

  function rCamerasView() {
    const wall = $('#view-cameras');
    if (state.view !== 'cameras') { wall.hidden = true; return; }
    stopWallStreams();
    wall.hidden = false;

    const cams = filteredWallCams();
    const namedCount = state.cams.filter(c => c.source === 'ring' || !GENERIC_CAM_RE.test(c.slug)).length;
    const gateCount = state.cams.filter(c => c.source === 'ring' || GATE_CAM_RE.test(c.slug)).length;

    wall.innerHTML = `
      <div class="subhead">
        <div>
          <span class="lbl">Live Surveillance · ${esc(state.info?.house_name || 'Home')}</span>
          <h1>Cameras</h1>
          <p class="lede">${cams.length} feeds · ★ pinned Nest feeds stream automatically; tap any tile to watch live</p>
        </div>
        <div class="block-acts">
          <div class="seg">
            <button class="${state.wallFilter === 'named' ? 'on' : ''}" data-a="wfilt|named">${esc(state.info?.house_name || 'Named')} (${namedCount})</button>
            <button class="${state.wallFilter === 'gate' ? 'on' : ''}" data-a="wfilt|gate">Exterior (${gateCount})</button>
            <button class="${state.wallFilter === 'all' ? 'on' : ''}" data-a="wfilt|all">All (${state.cams.length})</button>
          </div>
          <div class="seg">
            <button class="${state.wallCols === 2 ? 'on' : ''}" data-a="wcols|2">2×</button>
            <button class="${state.wallCols === 3 ? 'on' : ''}" data-a="wcols|3">3×</button>
            <button class="${state.wallCols === 4 ? 'on' : ''}" data-a="wcols|4">4×</button>
          </div>
          <button class="btn" data-a="wall-stream-all">Stream all</button>
          <button class="btn" data-a="wall-refresh">Refresh</button>
        </div>
      </div>
      <div class="wall-grid cols-${state.wallCols}">
        ${cams.map(c => {
          const isNest = c.source === 'nest';
          const pinned = isNest && state.pinCams.has(c.slug);
          return `<article class="wall-tile" data-cam="${esc(c.id)}">
            <div class="wall-media" data-a="spotlight|${esc(c.id)}">
              ${twilightSVG()}
              <img class="snap" alt="${esc(c.name)}">
              ${isNest ? `<video class="stream" autoplay playsinline muted></video>` : ''}
              <div class="cam-off" hidden><em>Camera off</em><small>${esc(c.name)} · turned off</small></div>
              <div class="cam-standby" hidden><em>${esc(c.name)}</em><small>Tap to stream live</small></div>
            </div>
            <div class="wall-foot">
              <div><b>${esc(c.name)}</b><small><i class="dot"></i><span class="wall-status">Queued…</span> · ${isNest ? 'Nest' : 'Ring'}</small></div>
              <div class="wall-foot-acts">
                ${isNest ? `<button class="star${pinned ? ' on' : ''}" data-a="wpin|${esc(c.slug)}|${esc(c.id)}" title="${pinned ? 'Unpin auto-live' : 'Pin auto-live'}">${pinned ? '★' : '☆'}</button>` : ''}
                <button class="btn sm" data-a="wtile-ref|${esc(c.id)}" title="Stream / Refresh">↻</button>
              </div>
            </div>
          </article>`;
        }).join('')}
      </div>
      <section class="section-block" id="cam-timeline-wrap" hidden></section>
    `;

    loadTimeline();
    wallLaunchSeq = 0;
    const byId = Object.fromEntries(cams.map(c => [c.id, c]));
    state.wallObserver = new IntersectionObserver(entries => {
      for (const ent of entries) {
        if (!ent.isIntersecting) continue;
        const id = ent.target.dataset.cam;
        const cam = byId[id];
        if (cam && !state.wallPeers.has(id)) {
          state.wallObserver.unobserve(ent.target);
          launchWallTile(cam);
        }
      }
    }, { rootMargin: '120px' });
    wall.querySelectorAll('.wall-tile').forEach(el => state.wallObserver.observe(el));
  }

  /* ---------- VIEW 4: SYSTEMS ---------- */
  function rSystemsView() {
    const el = $('#view-systems');
    if (state.view !== 'systems') { el.hidden = true; return; }
    el.hidden = false;

    const zones = state.climate?.zones || [];
    const climateCard = zones.length ? `<section class="card" style="--acc:var(--slate)">
      <header class="sh"><div class="sh-left"><h2>Climate · All ${zones.length} Zones</h2></div><span class="sub">Messana Radiant</span></header>
      <div class="zone-list">
        ${zones.map(z => {
          const { isCool, sch, daySp, curSp, setback } = zoneDisplay(z);
          const active = z.on && !setback && (isCool ? z.temperature > z.setpoint + 0.3 : z.temperature < z.setpoint - 0.3);
          const dotCls = (!z.on || setback) ? 'off' : active ? (isCool ? 'cool' : 'heat') : '';
          const modeTxt = !z.on ? 'Off' : setback ? `Setback · day ${daySp}°` : active ? (isCool ? 'Cooling' : 'Heating') : 'Holding';
          const schTxt = sch.hasSched
            ? ` · <button class="paused" data-a="msched|${esc(z.slug)}|${sch.on ? 'off' : 'on'}" title="${sch.on ? 'Pause schedule' : 'Resume schedule'}">${esc(sch.name)}${sch.on ? '' : ' (paused)'}</button>`
            : ' · Manual';
          return `<div class="zone">
            <div class="zn">
              <b>${esc(z.name)}</b>
              <small><i class="dot ${dotCls}"></i>${esc(modeTxt)}${z.humidity ? ` · ${Math.round(z.humidity)}%` : ''}${schTxt}</small>
            </div>
            <span class="num cur">${Number(z.temperature).toFixed(1)}°</span>
            <span class="arrow">→</span>
            ${stepper('mtemp|' + z.slug, setback ? daySp : curSp, false, setback ? 'Off' : null)}
          </div>`;
        }).join('')}
      </div>
    </section>` : '';

    const rulesList = state.rules || [];
    const sunSub = state.sunTimes ? `Sunrise ${state.sunTimes.sunrise} · Sunset ${state.sunTimes.sunset}` : 'Automations';
    const rulesCard = `<section class="card">
      <header class="sh">
        <div class="sh-left"><h2>Automations &amp; Rules</h2></div>
        <span class="sub num">${esc(sunSub)}</span>
      </header>
      ${state.rules == null
        ? `<p class="empty-note">Loading rules…</p>`
        : rulesList.length === 0
          ? `<p class="empty-note">No rules yet. Add sunrise/sunset or Lutron keypad triggers with <code>hctl rules add</code>.</p>`
          : `<div class="rules-list">${rulesList.map(r => {
              const trig = r.trigger === 'sun'
                ? `${titleize(r.sun_event)}${r.offset_min ? ` (${r.offset_min > 0 ? '+' : ''}${r.offset_min}m)` : ''}`
                : r.trigger === 'schedule'
                  ? `Daily ${r.time}`
                  : `${r.source}:${r.kind || '*'}${r.device ? ' · ' + r.device : ''}${r.value ? ' #' + r.value : ''}`;
              const act = r.routine ? `Routine: ${titleize(r.routine)}` : (r.steps?.length ? `${r.steps.length} step(s)` : (r.alert_title || 'Alert'));
              return `<div class="rule-row">
                <div class="rule-info">
                  <b>${esc(r.name)}</b>
                  <small>${esc(trig)} → ${esc(act)}${r.last_fired ? ` · last ${new Date(r.last_fired).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}` : ''}</small>
                </div>
                <div class="rule-acts">
                  <button class="btn sm" data-a="rule-test|${esc(r.slug)}">Test</button>
                  ${sw(r.enabled, `rule-toggle|${r.slug}|${r.enabled ? '0' : '1'}`, r.name)}
                </div>
              </div>`;
            }).join('')}</div>`}
    </section>`;

    const unifiCard = `<section class="card s6">
      <header class="sh"><div class="sh-left"><h2>Network · UniFi</h2></div><span class="sub">${state.unifi ? esc(state.unifi.info?.applicationVersion ? `v${state.unifi.info.applicationVersion}` : 'Connected') : 'Not linked'}</span></header>
      ${state.unifi
        ? `<div class="kv-grid">
            <div class="kv"><span class="lbl">Site</span><b class="num">${esc(typeof state.unifi.site === 'string' ? state.unifi.site : (state.unifi.site?.name || state.unifi.host || 'Default'))}</b></div>
            <div class="kv"><span class="lbl">Devices</span><b class="num">${esc(state.unifi.devices_online != null ? `${state.unifi.devices_online}${(state.unifi.devices_offline || 0) > 0 ? ` (${state.unifi.devices_offline} off)` : ' online'}` : (state.unifi.devices?.length ?? '—'))}</b></div>
            <div class="kv"><span class="lbl">Clients</span><b class="num">${esc(state.unifi.clients_total != null ? `${state.unifi.clients_total} (${state.unifi.clients_wireless ?? 0} Wi-Fi · ${state.unifi.clients_wired ?? 0} wired)` : (state.unifi.clients?.length ?? '—'))}</b></div>
          </div>`
        : `<p class="empty-note">Run <code>hctl unifi login --host 192.168.1.1</code> with a UniFi API key to monitor DHCP leases, PoE switches, and Wi-Fi presence.</p>`}
    </section>`;

    const adtCard = `<section class="card s6">
      <header class="sh"><div class="sh-left"><h2>Security · ADT Pulse</h2></div><span class="sub">${state.adt ? esc(state.adt.status || 'Connected') : 'Not linked'}</span></header>
      ${state.adt
        ? `<div class="chips">${[['stay', 'Arm Stay'], ['away', 'Arm Away'], ['disarm', 'Disarm']].map(([m, lbl]) =>
            `<button class="chip" data-a="adt|${m}">${lbl}</button>`
          ).join('')}</div>`
        : `<p class="empty-note">Run <code>hctl adt login</code> on the hub to view alarm status and arm/disarm from Overview and routines.</p>`}
    </section>`;

    const awairCard = state.awair.length ? `<section class="card s6">
      <header class="sh"><div class="sh-left"><h2>Air Quality · Awair</h2></div><span class="sub">${state.awair.filter(a => a.online).length}/${state.awair.length} live</span></header>
      <div class="aq-list">${state.awair.map(a => {
        if (!a.online) {
          return `<div class="aq-row"><span class="aq-name"><b>${esc(a.room || a.name)}</b></span><small class="aq-off">${esc(a.error || 'Offline')}</small></div>`;
        }
        const cls = a.score >= 80 ? 'good' : a.score >= 60 ? 'warn' : 'bad';
        return `<div class="aq-row">
          <span class="aq-name"><i class="dot ${cls}"></i><b>${esc(a.room || a.name)}</b> <span class="num">${a.score}</span></span>
          <span class="aq-vals num">${a.temp_f.toFixed(1)}° · ${Math.round(a.humid)}% · CO₂ ${a.co2} · VOC ${a.voc} · PM ${a.pm25}</span>
        </div>`;
      }).join('')}</div>
    </section>` : '';

    const avrCard = state.avr.length ? `<section class="card s6">
      <header class="sh"><div class="sh-left"><h2>AV Receiver · ${esc(state.avr[0].brand || 'Integra')}</h2></div><span class="sub">${esc(state.avr[0].model || 'eISCP')}</span></header>
      ${state.avr.map(r => {
        const isOn = r.power === 'on';
        const ins = Object.entries(r.inputs || {}).slice(0, 6);
        return `<div class="avr-block">
          <div class="room-media-bar">
            <span class="lbl">${esc(r.name)}${r.room ? ' · ' + esc(r.room) : ''}</span>
            <div class="seg">
              <button class="${isOn ? 'on' : ''}" data-a="avrpwr|${esc(r.slug)}|on">On</button>
              <button class="${!isOn ? 'on' : ''}" data-a="avrpwr|${esc(r.slug)}|off">Off</button>
            </div>
            <button class="chip sm${r.muted ? ' on' : ''}" data-a="avrmute|${esc(r.slug)}">${r.muted ? 'Muted' : 'Mute'}</button>
          </div>
          ${slider('avr-vol', r.slug, 'Volume', r.volume ?? 0, 'vol')}
          ${ins.length ? `<div class="chips">${ins.map(([code, lbl]) =>
            `<button class="chip sm${r.source_code === code && isOn ? ' on' : ''}" data-a="avrsrc|${esc(r.slug)}|${esc(code)}">${esc(lbl)}</button>`
          ).join('')}</div>` : ''}
        </div>`;
      }).join('')}
    </section>` : '';

    const audioCard = state.speakers.length ? `<section class="card">
      <header class="sh"><div class="sh-left"><h2>Speakers · All ${state.speakers.length} Zones</h2></div><span class="sub">WiiM Multiroom</span></header>
      <div class="sp-grid">${state.speakers.map(sp => slider('wiim-vol', sp.slug, sp.name, sp.status?.volume ?? 0, 'vol')).join('')}</div>
    </section>` : '';

    const entries = (state.auditEntries || []).filter(e => (e.phase === 'intent') === !!state.showIntents);
    const auditCard = `<section class="card activity">
      <header class="sh"><h2>Recent commands</h2>
        <div class="seg"><button data-a="audit-mode|results" aria-pressed="${!state.showIntents}" class="${state.showIntents?'':'on'}">Results</button>
        <button data-a="audit-mode|intent" aria-pressed="${!!state.showIntents}" class="${state.showIntents?'on':''}">Intent</button></div>
        <button class="btn sm" data-a="load-audit">Refresh</button>
      </header>
      ${state.showIntents ? '<p class="ha-hint">Requests logged before dispatch. See Results for command outcomes.</p>' : ''}
      ${state.auditEntries == null ? '<p class="empty-note">Loading activity…</p>' :
        !entries.length ? '<p class="empty-note">No matching activity.</p>' :
        entries.slice(0,20).map(e => {
          const cmd = [e.service, ...(e.args || [])].filter(Boolean).join(' ');
          const source = (e.source || 'cli').replace(/:ts:.+$/, ' · Tailscale');
          const label = e.phase === 'intent' ? 'Requested' : e.ok ? 'OK' : 'Failed';
          return `<div class="activity-row"><time class="num" title="${esc(e.ts)}">${esc(haTime(e.ts))}</time>
            <span class="audit-cmd">hctl ${esc(cmd)}${e.error ? `<span class="audit-err">${esc(e.error)}</span>` : ''}</span>
            <small>${esc(source)}</small>
            <small><i class="dot ${e.phase === 'intent' ? 'heat' : e.ok ? '' : 'err'}"></i>${label}${e.duration_ms ? ' · '+e.duration_ms+' ms' : ''}</small></div>`;
        }).join('')}
    </section>`;
    el.innerHTML = `
      <div class="subhead">
        <div>
          <span class="lbl">Whole-House Telemetry</span>
          <h1>Systems</h1>
          <p class="lede">Connected services and recent activity for ${esc(state.info?.house_name || 'the house')}</p>
        </div>
      </div>
      <div class="sys-grid">
        <section id="ha-systems" class="card" hidden></section>
        ${zones.length ? `<section class="card" id="sys-climate-graph" style="--acc:var(--slate)"></section>` : ''}
        ${rulesList.length ? rulesCard : ''}
        ${state.unifi || state.inv?.unifi?.configured ? unifiCard : ''}
        ${state.adt || state.inv?.adt?.configured ? adtCard : ''}
        ${awairCard}
        ${avrCard}
        ${climateCard}
        ${audioCard}
        ${auditCard}
      </div>
    `;
    renderHA();
    if (zones.length) renderMessanaGraphCard();
  }

  const CHART_COLORS = ['var(--bronze)', 'var(--slate)', 'var(--sage)', '#A3769D'];

  async function loadMessanaHistory(forceRefresh = false) {
    if (!state.inv?.messana?.configured) return;
    const mg = state.mGraph;
    mg.loading = true;
    renderMessanaGraphCard();
    try {
      const q = new URLSearchParams({ range: mg.range, zones: mg.zones.join(',') });
      if (forceRefresh) q.set('refresh', '1');
      mg.data = await apiJSON('/api/messana/history?' + q.toString());
      if (mg.data?.series?.length) {
        mg.zones = mg.data.series.map(s => s.slug);
      }
    } catch (e) {
      if (e.message !== 'unauthorized') toast(`Messana history — ${e.message}`, true);
    }
    mg.loading = false;
    renderMessanaGraphCard();
  }

  function renderMessanaGraphCard() {
    const el = $('#sys-climate-graph');
    if (!el || state.view !== 'systems') return;
    const mg = state.mGraph;
    const allZones = state.climate?.zones || [];
    const d = mg.data;
    const series = d?.series || [];
    const primary = series[0] || null;
    const summary = [...(d?.summary || [])];

    const sortFns = {
      duty: (a, b) => (b.duty_pct - a.duty_pct) || a.name.localeCompare(b.name),
      delta: (a, b) => (Math.abs(b.avg_delta) - Math.abs(a.avg_delta)) || a.name.localeCompare(b.name),
      cur: (a, b) => b.cur_temp - a.cur_temp,
      hum: (a, b) => (b.avg_humidity ?? -1) - (a.avg_humidity ?? -1),
      name: (a, b) => a.name.localeCompare(b.name),
    };
    summary.sort(sortFns[mg.sortBy] || sortFns.duty);

    const kpiHTML = primary && primary.samples > 0 ? `<div class="mg-kpis">
      <div class="kv">
        <span class="lbl">Temperature</span>
        <b class="num">${primary.avg_temp.toFixed(1)}°</b>
        <small class="num">${primary.min_temp.toFixed(1)}° – ${primary.max_temp.toFixed(1)}°</small>
      </div>
      <div class="kv">
        <span class="lbl">Avg Δ Target</span>
        <b class="num${primary.avg_delta > 1.2 ? ' warn-hi' : primary.avg_delta < -1.2 ? ' warn-lo' : ''}">${primary.avg_delta >= 0 ? '+' : ''}${primary.avg_delta.toFixed(1)}°</b>
        <small class="num">Over +${primary.max_overshoot.toFixed(1)}° · Under ${primary.max_undershoot > 0 ? '-' : ''}${primary.max_undershoot.toFixed(1)}°</small>
      </div>
      <div class="kv">
        <span class="lbl">Duty Cycle</span>
        <b class="num">${primary.duty_pct.toFixed(0)}%</b>
        <small class="num">${primary.active_hours.toFixed(1)}h calling</small>
      </div>
      <div class="kv">
        <span class="lbl">Humidity</span>
        <b class="num">${primary.avg_humidity != null ? `${primary.avg_humidity.toFixed(0)}%` : '—'}</b>
        <small class="num">${primary.min_humidity != null ? `${primary.min_humidity.toFixed(0)}% – ${primary.max_humidity.toFixed(0)}%` : 'No sensor'}</small>
      </div>
    </div>` : '';

    const legendBits = series.length > 1
      ? series.map((s, i) => `<span class="mg-leg-item">
          <i class="mg-swatch" style="background:${CHART_COLORS[i % CHART_COLORS.length]}"></i>${esc(s.name)}
          <button class="mg-x" data-a="mg-cmp|${esc(s.slug)}" title="Remove">×</button>
        </span>`).join('')
      : `<span class="mg-leg-item"><i class="mg-swatch" style="background:var(--bronze)"></i>Indoor</span>` +
        (mg.showTarget ? `<span class="mg-leg-item"><i class="mg-dash slate"></i>Target</span>` : '') +
        (mg.showDuty ? `<span class="mg-leg-item"><i class="mg-swatch duty"></i>Calling</span>` : '') +
        (mg.showDew ? `<span class="mg-leg-item"><i class="mg-dash stone"></i>Dew Point</span>` : '') +
        (mg.showBuf ? `<span class="mg-leg-item"><i class="mg-dash amber"></i>Buffer Tank</span>` : '');

    const tableHTML = summary.length ? `<div class="mg-table-wrap">
      <table class="mg-table">
        <thead><tr>
          <th><button data-a="mg-sort|name">Zone${mg.sortBy === 'name' ? ' ↓' : ''}</button></th>
          <th class="r"><button data-a="mg-sort|cur">Now${mg.sortBy === 'cur' ? ' ↓' : ''}</button></th>
          <th class="r">Min / Max</th>
          <th class="r"><button data-a="mg-sort|delta">Avg Δ SP${mg.sortBy === 'delta' ? ' ↓' : ''}</button></th>
          <th class="r"><button data-a="mg-sort|duty">Duty${mg.sortBy === 'duty' ? ' ↓' : ''}</button></th>
          <th class="r"><button data-a="mg-sort|hum">Hum${mg.sortBy === 'hum' ? ' ↓' : ''}</button></th>
          <th class="r">Cmp</th>
        </tr></thead>
        <tbody>
          ${summary.map(z => {
            const selIdx = mg.zones.indexOf(z.slug);
            const deltaCls = z.avg_delta > 1.2 ? 'warn-hi' : z.avg_delta < -1.2 ? 'warn-lo' : '';
            return `<tr class="${selIdx === 0 ? 'primary' : selIdx > 0 ? 'compared' : ''}">
              <td><button class="mg-zone-link" data-a="mg-zone|${esc(z.slug)}">${selIdx >= 0 ? `<i class="mg-swatch" style="background:${CHART_COLORS[selIdx % CHART_COLORS.length]}"></i>` : ''}${esc(z.name)}</button></td>
              <td class="r num">${z.cur_temp.toFixed(1)}°</td>
              <td class="r num" style="color:var(--ink2)">${z.min_temp.toFixed(1)}° / ${z.max_temp.toFixed(1)}°</td>
              <td class="r num ${deltaCls}">${z.avg_delta >= 0 ? '+' : ''}${z.avg_delta.toFixed(1)}°</td>
              <td class="r num"><span class="duty-cell"><span class="duty-bar"><i style="width:${Math.min(100, z.duty_pct)}%"></i></span>${z.duty_pct.toFixed(0)}%</span></td>
              <td class="r num" style="color:var(--ink2)">${z.avg_humidity != null ? `${z.avg_humidity.toFixed(0)}%` : '—'}</td>
              <td class="r"><button class="mini-btn${selIdx >= 0 ? ' on' : ''}" data-a="mg-cmp|${esc(z.slug)}" title="Toggle compare">${selIdx >= 0 ? '✓' : '+'}</button></td>
            </tr>`;
          }).join('')}
        </tbody>
      </table>
    </div>` : '';

    el.innerHTML = `
      <header class="sh">
        <div class="sh-left"><h2>Climate Analysis · Messana</h2></div>
        <div class="mg-head-acts">
          <div class="seg">
            ${['6h', '24h', '7d', '30d', '90d'].map(r => `<button class="${mg.range === r ? 'on' : ''}" data-a="mg-range|${r}">${r}</button>`).join('')}
          </div>
          <button class="btn sm" data-a="mg-csv" title="Download raw CSV">CSV</button>
          <button class="btn sm" data-a="mg-refresh"${mg.loading ? ' disabled' : ''}>${mg.loading ? '…' : '↻'}</button>
        </div>
      </header>
      <div class="mg-bar">
        <div class="mg-pick">
          <select id="mg-zone-select" aria-label="Primary climate zone">
            ${allZones.map(z => `<option value="${esc(z.slug)}"${mg.zones[0] === z.slug ? ' selected' : ''}>${esc(z.name)}</option>`).join('')}
          </select>
          <div class="mg-legend">${legendBits}</div>
        </div>
        <div class="chips">
          <button class="chip sm${mg.showTarget ? ' on' : ''}" data-a="mg-opt|showTarget">Target</button>
          <button class="chip sm${mg.showDuty ? ' on' : ''}" data-a="mg-opt|showDuty">Duty</button>
          <button class="chip sm${mg.showHum ? ' on' : ''}" data-a="mg-opt|showHum">Humidity</button>
          <button class="chip sm${mg.showDew ? ' on' : ''}" data-a="mg-opt|showDew">Dew Point</button>
          <button class="chip sm${mg.showBuf ? ' on' : ''}" data-a="mg-opt|showBuf">Buffer Tank</button>
        </div>
      </div>
      ${kpiHTML}
      <div class="mg-readout num" id="mg-readout">${d ? `Messana mBox${d.databases?.length ? ` · ${d.databases[0]} – ${d.databases[d.databases.length - 1]}` : ''} · hover chart to inspect` : 'Loading Messana mBox history…'}</div>
      <div class="mg-chart-box" id="mg-chart-box">${buildMessanaChartsHTML(series, mg, d)}</div>
      ${tableHTML}
    `;
    bindMessanaChartHover(series, mg);
  }

  function buildMessanaChartsHTML(series, mg, resp) {
    const primary = series[0];
    if (!primary || !primary.points || primary.points.length === 0) {
      return `<p class="empty-note">Recording every ~2 minutes. As samples accumulate, temperature curves, setpoint steps, duty-cycle bands, and humidity will plot here.</p>`;
    }
    const pts = primary.points;
    const W = 880, H = 250, padL = 44, padR = mg.showBuf ? 44 : 16, padT = 16, padB = 28;
    const plotW = W - padL - padR, plotH = H - padT - padB;

    // Anchor X-axis to the selected range window (from -> to) so 24h always reads as 24h.
    let minTS = resp?.from || Infinity, maxTS = resp?.to || -Infinity;
    let minY = Infinity, maxY = -Infinity;
    let minBuf = Infinity, maxBuf = -Infinity;
    for (const s of series) {
      for (const p of (s.points || [])) {
        if (p.ts < minTS) minTS = p.ts;
        if (p.ts > maxTS) maxTS = p.ts;
        if (p.t < minY) minY = p.t;
        if (p.t > maxY) maxY = p.t;
        if (mg.showTarget && series.length === 1 && p.sp > 0) {
          if (p.sp < minY) minY = p.sp;
          if (p.sp > maxY) maxY = p.sp;
        }
        if (mg.showDew && p.dp != null) {
          if (p.dp < minY) minY = p.dp;
          if (p.dp > maxY) maxY = p.dp;
        }
        if (mg.showBuf && p.buf != null) {
          if (p.buf < minBuf) minBuf = p.buf;
          if (p.buf > maxBuf) maxBuf = p.buf;
        }
      }
    }
    if (maxTS <= minTS) { minTS -= 3600; maxTS += 60; }
    const padY = Math.max(1.5, (maxY - minY) * 0.16);
    minY = Math.floor(minY - padY);
    maxY = Math.ceil(maxY + padY);
    if (maxY - minY < 4) { minY -= 2; maxY += 2; }
    const rawSpan = maxY - minY;
    const yStep = rawSpan <= 6 ? 1 : rawSpan <= 14 ? 2 : rawSpan <= 30 ? 5 : 10;
    minY = Math.floor(minY / yStep) * yStep;
    maxY = Math.ceil(maxY / yStep) * yStep;

    const hasBuf = mg.showBuf && minBuf < Infinity;
    if (hasBuf) {
      minBuf = Math.floor(minBuf - 3);
      maxBuf = Math.ceil(maxBuf + 3);
      if (maxBuf - minBuf < 6) { minBuf -= 3; maxBuf += 3; }
    }

    const xOf = ts => padL + ((ts - minTS) / (maxTS - minTS)) * plotW;
    const yOf = v => padT + (1 - (v - minY) / (maxY - minY)) * plotH;
    const yBufOf = v => padT + (1 - (v - minBuf) / (maxBuf - minBuf)) * plotH;

    // Exact-integer Y gridlines
    let gridSVG = '';
    const tickVals = [];
    for (let v = minY; v <= maxY + 0.001; v += yStep) tickVals.push(v);
    for (let i = 0; i < tickVals.length; i++) {
      const val = tickVals[i];
      const y = yOf(val).toFixed(1);
      gridSVG += `<line x1="${padL}" y1="${y}" x2="${W - padR}" y2="${y}" class="mg-grid"/>` +
        `<text x="${padL - 8}" y="${(Number(y) + 4).toFixed(1)}" text-anchor="end" class="mg-ax">${Math.round(val)}°</text>`;
      if (hasBuf && tickVals.length > 1) {
        const bVal = minBuf + (maxBuf - minBuf) * (i / (tickVals.length - 1));
        gridSVG += `<text x="${W - padR + 8}" y="${(Number(y) + 4).toFixed(1)}" text-anchor="start" class="mg-ax mg-ax-buf">${Math.round(bVal)}°</text>`;
      }
    }

    // X time ticks
    const xTicks = 6;
    const longRange = mg.range === '7d' || mg.range === '30d' || mg.range === '90d';
    for (let i = 0; i <= xTicks; i++) {
      const ts = minTS + (maxTS - minTS) * (i / xTicks);
      const x = xOf(ts).toFixed(1);
      const dt = new Date(ts * 1000);
      const lbl = longRange
        ? dt.toLocaleDateString([], { month: 'short', day: 'numeric' })
        : dt.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
      gridSVG += `<text x="${x}" y="${H - 7}" text-anchor="${i === 0 ? 'start' : i === xTicks ? 'end' : 'middle'}" class="mg-ax">${esc(lbl)}</text>`;
    }

    // Heating/Cooling duty bands along bottom of plot for primary zone
    let dutySVG = '';
    if (mg.showDuty && pts.length > 0) {
      const spanFrac = pts.length > 1 ? Math.max(2, (xOf(pts[pts.length - 1].ts) - xOf(pts[0].ts)) / (pts.length - 1)) : 6;
      const bw = Math.max(3, Math.min(18, spanFrac));
      for (const p of pts) {
        if (!p.a) continue;
        const x = Math.max(padL, xOf(p.ts) - bw / 2);
        dutySVG += `<rect x="${x.toFixed(1)}" y="${(padT + plotH - 16).toFixed(1)}" width="${bw.toFixed(1)}" height="16" rx="2" class="mg-duty"/>`;
      }
    }

    // Dew point dashed line
    let dewSVG = '';
    if (mg.showDew) {
      const dewPts = pts.filter(p => p.dp != null);
      if (dewPts.length > 1) {
        const dStr = dewPts.map((p, i) => `${i === 0 ? 'M' : 'L'}${xOf(p.ts).toFixed(1)},${yOf(p.dp).toFixed(1)}`).join(' ');
        dewSVG += `<path d="${dStr}" class="mg-air-line"/>`;
      }
    }

    // Buffer tank dashed line (right axis)
    let bufSVG = '';
    if (hasBuf) {
      const bufPts = pts.filter(p => p.buf != null);
      if (bufPts.length > 1) {
        const dStr = bufPts.map((p, i) => `${i === 0 ? 'M' : 'L'}${xOf(p.ts).toFixed(1)},${yBufOf(p.buf).toFixed(1)}`).join(' ');
        bufSVG += `<path d="${dStr}" class="mg-buf-line"/>`;
      }
      if (bufPts.length > 0 && bufPts.length <= 12) {
        for (const p of bufPts) bufSVG += `<circle cx="${xOf(p.ts).toFixed(1)}" cy="${yBufOf(p.buf).toFixed(1)}" r="2.8" fill="var(--amber)"/>`;
      }
    }

    // Target setpoint step-line (single-zone focus)
    let spSVG = '';
    if (mg.showTarget && series.length === 1) {
      const spPts = pts.filter(p => p.sp > 0);
      if (spPts.length > 1) {
        let dStr = `M${xOf(spPts[0].ts).toFixed(1)},${yOf(spPts[0].sp).toFixed(1)}`;
        for (let i = 1; i < spPts.length; i++) {
          dStr += ` H${xOf(spPts[i].ts).toFixed(1)} V${yOf(spPts[i].sp).toFixed(1)}`;
        }
        spSVG = `<path d="${dStr}" class="mg-sp-line"/>`;
      } else if (spPts.length === 1) {
        const y = yOf(spPts[0].sp).toFixed(1);
        const x = xOf(spPts[0].ts);
        spSVG = `<line x1="${Math.max(padL, x - 24).toFixed(1)}" y1="${y}" x2="${Math.min(W - padR, x + 24).toFixed(1)}" y2="${y}" class="mg-sp-line"/>`;
      }
    }

    // Zone temperature lines (+ soft vertical fade gradient on single primary curve)
    let linesSVG = '';
    series.forEach((s, idx) => {
      const sp = s.points || [];
      if (!sp.length) return;
      const col = CHART_COLORS[idx % CHART_COLORS.length];
      if (sp.length > 1) {
        const pathD = sp.map((p, i) => `${i === 0 ? 'M' : 'L'}${xOf(p.ts).toFixed(1)},${yOf(p.t).toFixed(1)}`).join(' ');
        if (series.length === 1) {
          const areaD = `${pathD} L${xOf(sp[sp.length - 1].ts).toFixed(1)},${(padT + plotH).toFixed(1)} L${xOf(sp[0].ts).toFixed(1)},${(padT + plotH).toFixed(1)} Z`;
          linesSVG += `<path d="${areaD}" fill="url(#mg-area-grad)"/>`;
        }
        linesSVG += `<path d="${pathD}" stroke="${col}" class="mg-line"/>`;
      }
      if (sp.length <= 20) {
        for (const p of sp) {
          linesSVG += `<circle cx="${xOf(p.ts).toFixed(1)}" cy="${yOf(p.t).toFixed(1)}" r="3.4" fill="${col}"/>`;
        }
      }
    });

    // Optional Humidity companion mini-chart (preserve true aspect ratio so dots stay round!)
    let humChart = '';
    if (mg.showHum) {
      const hPts = pts.filter(p => p.h != null);
      if (hPts.length > 0) {
        const HH = 104, hPadT = 12, hPadB = 18, hPlotH = HH - hPadT - hPadB;
        let minH = 30, maxH = 70;
        for (const s of series) {
          for (const p of (s.points || [])) {
            if (p.h != null) {
              if (p.h - 4 < minH) minH = Math.max(0, Math.floor(p.h - 5));
              if (p.h + 4 > maxH) maxH = Math.min(100, Math.ceil(p.h + 5));
            }
          }
        }
        const yhOf = v => hPadT + (1 - (v - minH) / (maxH - minH)) * hPlotH;
        let hGrid = '';
        for (const v of [minH, Math.round((minH + maxH) / 2), maxH]) {
          const y = yhOf(v).toFixed(1);
          hGrid += `<line x1="${padL}" y1="${y}" x2="${W - padR}" y2="${y}" class="mg-grid"/>` +
            `<text x="${padL - 8}" y="${(Number(y) + 3.5).toFixed(1)}" text-anchor="end" class="mg-ax">${v}%</text>`;
        }
        let hLines = '';
        series.forEach((s, idx) => {
          const sp = (s.points || []).filter(p => p.h != null);
          if (!sp.length) return;
          const col = CHART_COLORS[idx % CHART_COLORS.length];
          if (sp.length > 1) {
            const pathD = sp.map((p, i) => `${i === 0 ? 'M' : 'L'}${xOf(p.ts).toFixed(1)},${yhOf(p.h).toFixed(1)}`).join(' ');
            hLines += `<path d="${pathD}" stroke="${col}" class="mg-line thin"/>`;
          }
          if (sp.length <= 20) {
            for (const p of sp) hLines += `<circle cx="${xOf(p.ts).toFixed(1)}" cy="${yhOf(p.h).toFixed(1)}" r="3" fill="${col}"/>`;
          }
        });
        humChart = `<div class="mg-sub-label"><span class="lbl">Relative Humidity</span></div>
          <svg class="mg-svg hum" viewBox="0 0 ${W} ${HH}">
            ${hGrid}${hLines}
            <line id="mg-xhair-h" x1="0" y1="${hPadT}" x2="0" y2="${hPadT + hPlotH}" class="mg-xhair" hidden/>
          </svg>`;
      }
    }

    return `<svg class="mg-svg" id="mg-main-svg" viewBox="0 0 ${W} ${H}" data-mints="${minTS}" data-maxts="${maxTS}" data-miny="${minY}" data-maxy="${maxY}" data-padl="${padL}" data-padr="${padR}" data-padt="${padT}" data-ploth="${plotH}">
      <defs>
        <linearGradient id="mg-area-grad" x1="0" y1="0" x2="0" y2="1">
          <stop offset="0%" stop-color="var(--bronze)" stop-opacity="0.18"/>
          <stop offset="100%" stop-color="var(--bronze)" stop-opacity="0"/>
        </linearGradient>
      </defs>
      ${gridSVG}${dutySVG}${dewSVG}${bufSVG}${spSVG}${linesSVG}
      <line id="mg-xhair" x1="0" y1="${padT}" x2="0" y2="${padT + plotH}" class="mg-xhair" hidden/>
      <g id="mg-xdots"></g>
    </svg>${humChart}`;
  }

  function bindMessanaChartHover(series, mg) {
    const svg = $('#mg-main-svg');
    const readout = $('#mg-readout');
    if (!svg || !readout || !series.length || !(series[0].points || []).length) return;
    const minTS = Number(svg.dataset.mints), maxTS = Number(svg.dataset.maxts);
    const minY = Number(svg.dataset.miny), maxY = Number(svg.dataset.maxy);
    const padL = Number(svg.dataset.padl), padR = Number(svg.dataset.padr);
    const padT = Number(svg.dataset.padt), plotH = Number(svg.dataset.ploth);
    const W = 880, plotW = W - padL - padR;
    const xOf = ts => padL + ((ts - minTS) / (maxTS - minTS)) * plotW;
    const yOf = v => padT + (1 - (v - minY) / (maxY - minY)) * plotH;
    const xhair = $('#mg-xhair'), xhairH = $('#mg-xhair-h'), xdots = $('#mg-xdots');
    const defaultText = readout.textContent;

    const nearest = (pts, ts) => {
      let best = pts[0], bestD = Math.abs(pts[0].ts - ts);
      for (const p of pts) {
        const d = Math.abs(p.ts - ts);
        if (d < bestD) { best = p; bestD = d; }
      }
      return best;
    };

    svg.addEventListener('pointermove', e => {
      const rect = svg.getBoundingClientRect();
      const vx = ((e.clientX - rect.left) / rect.width) * W;
      const clamped = Math.max(padL, Math.min(W - padR, vx));
      const hoverTS = minTS + ((clamped - padL) / plotW) * (maxTS - minTS);
      const p0 = nearest(series[0].points, hoverTS);
      const sx = xOf(p0.ts).toFixed(1);
      if (xhair) { xhair.setAttribute('x1', sx); xhair.setAttribute('x2', sx); xhair.hidden = false; }
      if (xhairH) { xhairH.setAttribute('x1', sx); xhairH.setAttribute('x2', sx); xhairH.hidden = false; }

      const dtStr = new Date(p0.ts * 1000).toLocaleString([], { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
      const bits = [dtStr];
      let dotsHTML = '';
      series.forEach((s, i) => {
        const pt = nearest(s.points, p0.ts);
        const col = CHART_COLORS[i % CHART_COLORS.length];
        dotsHTML += `<circle cx="${xOf(pt.ts).toFixed(1)}" cy="${yOf(pt.t).toFixed(1)}" r="4.5" fill="${col}" stroke="var(--card)" stroke-width="2"/>`;
        const extra = series.length === 1
          ? ` (sp ${pt.sp.toFixed(0)}°${pt.a ? ' · Calling' : ''}${pt.h != null ? ` · ${pt.h.toFixed(0)}%` : ''})`
          : '';
        bits.push(`${s.name}: ${pt.t.toFixed(1)}°${extra}`);
      });
      if (mg.showDew && p0.dp != null) bits.push(`Dew Pt: ${p0.dp.toFixed(1)}°`);
      if (mg.showBuf && p0.buf != null) bits.push(`Buffer: ${p0.buf.toFixed(1)}°`);
      if (xdots) xdots.innerHTML = dotsHTML;
      readout.textContent = bits.join(' · ');
    });
    svg.addEventListener('pointerleave', () => {
      if (xhair) xhair.hidden = true;
      if (xhairH) xhairH.hidden = true;
      if (xdots) xdots.innerHTML = '';
      readout.textContent = defaultText;
    });
  }

  async function loadRules() {
    try {
      const data = await apiJSON('/api/rules');
      state.rules = data.rules || [];
      if (data.sunrise && data.sunset) state.sunTimes = { sunrise: data.sunrise, sunset: data.sunset };
      if (state.view === 'systems') rSystemsView();
    } catch {}
  }

  async function loadTimeline() {
    try {
      const data = await apiJSON('/api/timeline?limit=18');
      state.timeline = data.entries || [];
      renderTimeline();
    } catch {}
  }

  function renderTimeline() {
    const wrap = $('#cam-timeline-wrap');
    if (!wrap || state.view !== 'cameras') return;
    const items = (state.timeline || []).filter(e => e.has_image || e.kind === 'ding' || e.kind === 'person');
    if (!items.length) { wrap.hidden = true; return; }
    wrap.hidden = false;
    wrap.innerHTML = `
      <div class="block-head">
        <div>
          <span class="lbl">Local 72h Buffer</span>
          <h2>Recent Activity</h2>
        </div>
        <button class="btn sm" data-a="load-timeline">Refresh</button>
      </div>
      <div class="tl-strip">
        ${items.map(e => {
          const ts = e.ts ? new Date(e.ts).toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' }) : '';
          return `<button class="tl-item" data-a="tl-open|${esc(e.id)}">
            <div class="tl-thumb">${e.has_image ? `<img data-tl-img="${esc(e.id)}" alt="${esc(e.name || e.device)}">` : twilightSVG()}</div>
            <div class="tl-meta"><b>${esc(e.name || titleize(e.device))}</b><small>${esc(titleize(e.kind))} · ${esc(ts)}</small></div>
          </button>`;
        }).join('')}
      </div>
    `;
    wrap.querySelectorAll('img[data-tl-img]').forEach(async img => {
      try {
        const res = await apiFetch(`/api/timeline/image/${encodeURIComponent(img.dataset.tlImg)}`);
        if (res.ok) { img.src = URL.createObjectURL(await res.blob()); img.classList.add('loaded'); }
      } catch {}
    });
  }

  async function loadAudit() {
    try {
      const data = await apiJSON('/api/audit?limit=100');
      state.auditEntries = (data.entries || []).reverse();
      if (state.view === 'systems') rSystemsView();
    } catch {}
  }

  /* ---------- Single Camera & Spotlight ---------- */
  function stopNestWebRTC() {
    if (state.nestSession) { clearInterval(state.nestSession.timer); state.nestSession = null; }
    if (state.nestPC) { try { state.nestPC.close(); } catch {} state.nestPC = null; }
    state.nestStream = null; state.nestPlaying = false; state.nestOff = false;
  }

  async function startNestWebRTC(deviceSlug) {
    stopNestWebRTC();
    state.camLoading = true;
    rArrival();
    try {
      const pc = new RTCPeerConnection({ iceServers: [] });
      state.nestPC = pc;
      const remoteStream = new MediaStream();
      state.nestStream = remoteStream;
      const vid = $('#nest-video');
      if (vid) {
        vid.srcObject = remoteStream;
        vid.onloadeddata = vid.onplaying = () => {
          if (state.nestPC !== pc) return;
          state.nestPlaying = true; state.camLoading = false; updateCamHUD();
        };
      }
      pc.ontrack = ev => {
        if (state.nestPC !== pc) return;
        remoteStream.addTrack(ev.track);
        const v = $('#nest-video');
        if (v) v.play().catch(() => {});
      };
      pc.addTransceiver('audio', { direction: 'recvonly' });
      pc.addTransceiver('video', { direction: 'recvonly' });
      pc.createDataChannel('dataSendChannel');
      const offer = await pc.createOffer();
      await pc.setLocalDescription(offer);
      const resp = await apiJSON('/api/nest/webrtc', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ device: deviceSlug, offer_sdp: offer.sdp }),
      });
      if (state.nestPC !== pc) return;
      await pc.setRemoteDescription({ type: 'answer', sdp: resp.answer_sdp });
      const timer = setInterval(() => {
        if (!state.nestSession) return;
        apiJSON('/api/nest/webrtc/extend', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ device: deviceSlug, media_session_id: state.nestSession.media_session_id }),
        }).then(ext => { if (state.nestSession && ext.media_session_id) state.nestSession.media_session_id = ext.media_session_id; }).catch(() => {});
      }, 210000);
      state.nestSession = { device: deviceSlug, media_session_id: resp.media_session_id, timer };
    } catch (e) {
      stopNestWebRTC();
      state.camLoading = false;
      if (e.code === 'camera_off' || /not available for streaming|turned off/i.test(e.message || '')) state.nestOff = true;
      else if (e.message !== 'unauthorized') toast(`nest webrtc ${deviceSlug} — ${e.message}`, true);
      updateCamHUD();
    }
  }

  async function loadCamera(camId) {
    const cam = state.cams.find(c => c.id === camId);
    if (!cam) return;
    if (cam.source === 'nest') return startNestWebRTC(cam.slug);
    stopNestWebRTC();
    state.camLoading = true;
    rArrival();
    try {
      const res = await apiFetch(`/api/ring/snapshot?device=${encodeURIComponent(cam.slug)}`);
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      const blob = await res.blob();
      if (state.camURL) URL.revokeObjectURL(state.camURL);
      state.camURL = URL.createObjectURL(blob);
      state.camTS = new Date();
    } catch (e) {
      if (e.message !== 'unauthorized') toast(`ring snapshot ${cam.slug} — ${e.message}`, true);
    } finally {
      state.camLoading = false;
      rArrival();
    }
  }

  function openSpotlight(camId) {
    const cam = state.cams.find(c => c.id === camId);
    const entry = state.wallPeers.get(camId);
    const lb = $('#lightbox');
    if (!cam || !lb) return;
    state.spotlightId = camId;
    const gateDoor = state.doors.find(d => d.kind === 'cco' && /gate/i.test(d.slug));
    lb.hidden = false;
    lb.innerHTML = `<div class="lb-card">
      <div class="lb-media">
        ${cam.source === 'nest'
          ? `<video id="lb-video" autoplay playsinline muted controls></video>`
          : `<img id="lb-img" src="${esc(entry?.blobURL || '')}" alt="${esc(cam.name)}">`}
      </div>
      <div class="lb-bar">
        <div><span class="lbl">${cam.source === 'ring' ? 'Ring Snapshot' : 'Google Nest · WebRTC Live'}</span><h3>${esc(cam.name)}</h3></div>
        <div class="lb-acts">
          ${gateDoor ? `<button class="btn" id="lb-gate-btn" data-a="lb-gate|${esc(gateDoor.slug)}">Open ${esc(gateDoor.name)}</button>` : ''}
          <button class="btn" data-a="wtile-ref|${esc(cam.id)}">Refresh</button>
          <button class="btn primary" data-a="lb-close">Close</button>
        </div>
      </div>
    </div>`;
    if (cam.source === 'nest') {
      if (entry?.stream) {
        const v = $('#lb-video');
        if (v) { v.srcObject = entry.stream; v.play().catch(() => {}); }
      } else {
        state.offCams.delete(cam.slug); saveOffCams();
        stopWallTile(camId); connectWallTile(cam);
      }
    }
  }
  function closeSpotlight() {
    state.spotlightId = null;
    const lb = $('#lightbox');
    if (lb) { lb.hidden = true; lb.innerHTML = ''; }
  }

  /* ---------- Navigation & Rendering ---------- */
  function renderCurrentView() {
    rHeader();
    $('#view-overview').hidden = state.view !== 'overview';
    $('#view-rooms').hidden = state.view !== 'rooms';
    $('#view-cameras').hidden = state.view !== 'cameras';
    $('#view-systems').hidden = state.view !== 'systems';
    $('#view-scenes').hidden = state.view !== 'scenes';
    $('#view-schedules').hidden = state.view !== 'schedules';
    planner.view();
    if (state.view === 'overview') { rArrival(); rPool(); rOverviewRooms(); rOverviewAudio(); renderHA(); }
    else if (state.view === 'rooms') rRoomsView();
    else if (state.view === 'cameras') rCamerasView();
    else if (state.view === 'systems') { rSystemsView(); loadAudit(); loadRules(); loadMessanaHistory(); }
  }

  function setView(v) {
    if (!['overview', 'rooms', 'cameras', 'scenes', 'schedules', 'systems'].includes(v)) v = 'overview';
    if (v === state.view) return;
    if (state.view === 'overview') stopNestWebRTC();
    if (state.view === 'cameras') stopWallStreams();
    state.view = v;
    try { history.replaceState(null, '', v === 'overview' ? '#' : '#' + v); } catch {}
    renderCurrentView();
    if (v === 'overview' && state.camId && !state.camURL && !state.nestStream) loadCamera(state.camId);
  }

  /* ---------- Live SSE ---------- */
  function applyLiveLutronLevel(slugKey, lvl) {
    state.levels[slugKey] = Math.round(lvl);
    document.querySelectorAll(`input[data-slug="${CSS.escape(slugKey)}"]`).forEach(sl => {
      if (document.activeElement === sl) return;
      const v = Math.max(0, Math.min(100, Math.round(lvl)));
      sl.value = String(v);
      sl.style.setProperty('--v', v + '%');
      if (sl.nextElementSibling) sl.nextElementSibling.textContent = fmtVal(sl.dataset.kind, v);
    });
    rLede();
  }

  async function startEvents() {
    if (sseAbort) sseAbort.abort();
    sseAbort = new AbortController();
    try {
      const res = await fetch('/api/events', { headers: authHeaders(), signal: sseAbort.signal });
      if (!res.ok || !res.body) return;
      const reader = res.body.getReader();
      const dec = new TextDecoder();
      let buf = '';
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        buf += dec.decode(value, { stream: true });
        let idx;
        while ((idx = buf.indexOf('\n\n')) >= 0) {
          const chunk = buf.slice(0, idx); buf = buf.slice(idx + 2);
          const dl = chunk.split('\n').find(l => l.startsWith('data:'));
          if (dl) { try { handleEvent(JSON.parse(dl.slice(5).trim())); } catch {} }
        }
      }
    } catch {}
    if (!sseAbort.signal.aborted) setTimeout(startEvents, 5000);
  }

  async function handleEvent(ev) {
    if (!ev) return;
    if (ev.source === 'lutron' && ev.kind === 'output' && ev.device) {
      const v = Number(ev.value);
      if (!Number.isNaN(v)) applyLiveLutronLevel(ev.device, v);
      return;
    }
    if (ev.source === 'state' && ev.kind === 'nest_snap' && ev.device) {
      state.nestSnaps[ev.device] = ev.ts || new Date().toISOString();
      if (state.view === 'cameras') {
        const cam = state.cams.find(c => c.source === 'nest' && c.slug === ev.device);
        const cur = cam && state.wallPeers.get(cam.id);
        if (cam && (!cur || cur.standby)) { stopWallTile(cam.id); loadCachedWallThumb(cam); }
      }
      return;
    }
    if (ev.source === 'state' && ev.kind === 'updated') {
      try {
        const st = await apiJSON('/api/state');
        applyHubState(st);
        rHeader();
        if (state.view === 'overview') { rPool(); rOverviewRooms(); rOverviewAudio(); rDoors(); }
        else if (state.view === 'rooms') rRoomsView();
        else if (state.view === 'systems') { rSystemsView(); loadAudit(); loadRules(); }
      } catch {}
      return;
    }
    if (ev.source !== 'ring' && ev.source !== 'nest' && ev.source !== 'watchdog' && ev.source !== 'rule') return;
    $('#alert-title').textContent = `${ev.house || 'Camera'} · ${ev.name || ev.device}`;
    $('#alert-msg').textContent = ev.message || 'Activity detected';
    const actEl = $('#alert-actions');
    actEl.innerHTML = (ev.action_args?.length ? `<button class="btn primary sm" id="alert-act-btn">${esc(ev.action_label || 'Open')}</button>` : '') +
      `<button class="btn sm" id="alert-dismiss">Dismiss</button>`;
    $('#alert-banner').hidden = false;
    const actBtn = $('#alert-act-btn');
    if (actBtn) actBtn.onclick = async () => { actBtn.disabled = true; try { await hctlExec(ev.action_args); toast(`hctl ${ev.action_args.join(' ')}`); } finally { actBtn.disabled = false; } };
    $('#alert-dismiss').onclick = () => { $('#alert-banner').hidden = true; };
    const match = state.cams.find(c => c.source === ev.source && c.slug === ev.device);
    if (match) state.camId = match.id;
    if (ev.snapshot_id) {
      try {
        const res = await apiFetch(`/api/snapshot/${encodeURIComponent(ev.snapshot_id)}`);
        if (res.ok) {
          const blob = await res.blob();
          if (state.camURL) URL.revokeObjectURL(state.camURL);
          state.camURL = URL.createObjectURL(blob); state.camTS = new Date();
          if (state.view === 'overview') rArrival();
        }
      } catch {}
    }
  }

  /* ---------- Hydration & Boot ---------- */
  async function hydrateLights() {
    if (!state.inv?.lutron?.configured || state.lightsSyncing) return;
    state.lightsSyncing = true;
    if (state.view === 'overview') rOverviewRooms();
    else if (state.view === 'rooms') rRoomsView();
    try {
      const [lights, shades] = await Promise.allSettled([
        hctlExec(['lutron', 'lights', '--live', '--json'], { parseJSON: true, silent: true }),
        hctlExec(['lutron', 'shades', '--live', '--json'], { parseJSON: true, silent: true }),
      ]);
      for (const res of [lights, shades]) {
        if (res.status === 'fulfilled' && Array.isArray(res.value)) {
          for (const it of res.value) if (it.slug && typeof it.level === 'number') state.levels[it.slug] = Math.round(it.level);
        }
      }
      state.lightsSynced = true;
    } finally {
      state.lightsSyncing = false;
      if (state.view === 'overview') rOverviewRooms();
      else if (state.view === 'rooms') rRoomsView();
      rLede();
    }
  }

  async function boot(fullSync = false) {
    $('#btn-refresh').classList.add('spin');
    try {
      const [info, rtResp, hubState, prefs] = await Promise.all([
        apiJSON('/api/info'),
        apiJSON('/api/routines').catch(() => ({ routines: [] })),
        apiJSON(fullSync ? '/api/state?refresh=1' : '/api/state').catch(() => null),
        apiJSON('/api/ui/prefs').catch(() => null),
      ]);
      if (prefs) {
        if (Array.isArray(prefs.room_order) && prefs.room_order.length) {
          state.roomOrder = prefs.room_order; saveList(ORDER_KEY, state.roomOrder);
        }
        if (Array.isArray(prefs.fav_rooms) && prefs.fav_rooms.length) {
          state.favRooms = new Set(prefs.fav_rooms); saveSet(FAV_KEY, state.favRooms);
        }
        if (Array.isArray(prefs.pin_cams) && prefs.pin_cams.length) {
          state.pinCams = new Set(prefs.pin_cams); saveSet(PIN_CAMS_KEY, state.pinCams);
        }
      }
      state.info = info;
      state.routines = rtResp.routines || [];
      state.revisions = rtResp.revisions || {};
      $('#auth-card').hidden = true;

      if (hubState?.inventory) applyHubState(hubState);
      else ingestInventory(await hctlExec(['inventory', '--json'], { parseJSON: true, silent: true }));

      const hash = location.hash.replace(/^#/, '');
      if (['rooms', 'cameras', 'scenes', 'schedules', 'systems'].includes(hash)) state.view = hash;
      renderCurrentView();

      const pending = [refreshHA()];
      if (state.view === 'overview' && state.camId) pending.push(loadCamera(state.camId));
      if (fullSync || !state.lightsSynced) pending.push(hydrateLights());
      Promise.allSettled(pending).finally(() => $('#btn-refresh').classList.remove('spin'));

      if (!sseAbort) startEvents();
    } catch (e) {
      $('#btn-refresh').classList.remove('spin');
      if (e.message !== 'unauthorized') toast(e.message, true);
    }
  }

  /* ---------- Actions ---------- */
  const actions = {
    ha: haAction,
    view(v) { setView(v); },
    rfloor(f) { state.roomFloor = f; state.roomQuery = ''; rRoomsView(); },
    'sync-lights'() { hydrateLights(); },
    'audit-mode'(mode) { state.showIntents = mode === 'intent'; rSystemsView(); },
    'load-audit'() { loadAudit(); },
    'load-timeline'() { loadTimeline(); },
    mgraph(zSlug) {
      state.mGraph.zones = [zSlug];
      setView('systems');
      setTimeout(() => { $('#sys-climate-graph')?.scrollIntoView({ behavior: 'smooth', block: 'start' }); }, 60);
    },
    'mg-range'(r) { state.mGraph.range = r; loadMessanaHistory(); },
    'mg-refresh'() { loadMessanaHistory(true); },
    'mg-zone'(zSlug) {
      state.mGraph.zones = [zSlug];
      loadMessanaHistory();
    },
    'mg-cmp'(zSlug) {
      const idx = state.mGraph.zones.indexOf(zSlug);
      if (idx >= 0) {
        if (state.mGraph.zones.length > 1) state.mGraph.zones.splice(idx, 1);
      } else {
        if (state.mGraph.zones.length >= 4) state.mGraph.zones.pop();
        state.mGraph.zones.push(zSlug);
      }
      loadMessanaHistory();
    },
    'mg-opt'(key) {
      state.mGraph[key] = !state.mGraph[key];
      renderMessanaGraphCard();
    },
    'mg-sort'(col) {
      state.mGraph.sortBy = col;
      renderMessanaGraphCard();
    },
    async 'mg-csv'() {
      try {
        const q = new URLSearchParams({ range: state.mGraph.range, zones: state.mGraph.zones.join(','), format: 'csv' });
        const res = await apiFetch('/api/messana/history?' + q.toString());
        if (!res.ok) throw new Error(`HTTP ${res.status}`);
        const blob = await res.blob();
        const a = document.createElement('a');
        a.href = URL.createObjectURL(blob);
        a.download = `messana-${state.mGraph.zones[0] || 'all'}-${state.mGraph.range}.csv`;
        a.click();
        setTimeout(() => URL.revokeObjectURL(a.href), 5000);
      } catch (e) { toast(e.message, true); }
    },
    async 'tl-open'(id) {
      const e = (state.timeline || []).find(x => x.id === id);
      const lb = $('#lightbox');
      if (!e || !lb) return;
      state.spotlightId = 'tl:' + id;
      lb.hidden = false;
      const ts = e.ts ? new Date(e.ts).toLocaleString([], { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' }) : '';
      lb.innerHTML = `<div class="lb-card">
        <div class="lb-media"><img id="lb-tl-img" alt="${esc(e.name || e.device)}"></div>
        <div class="lb-bar">
          <div><b>${esc(e.name || titleize(e.device))}</b><br><small>${esc(e.message || titleize(e.kind))} · ${esc(ts)}</small></div>
          <div class="lb-acts"><button class="btn primary sm" data-a="lb-close">Close</button></div>
        </div>
      </div>`;
      if (e.has_image) {
        try {
          const res = await apiFetch(`/api/timeline/image/${encodeURIComponent(id)}`);
          if (res.ok) { const img = $('#lb-tl-img'); if (img) img.src = URL.createObjectURL(await res.blob()); }
        } catch {}
      }
    },
    async 'capture-routine'() {
      const name = await planner.ask({heading:'Capture lighting', detail:'Save the current lights as a routine.', action:'Save routine', input:true, icon:'light'});
      if (!name || !name.trim()) return;
      try {
        const res = await apiJSON('/api/routines/capture', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ name: name.trim(), include_shades: false }),
        });
        state.routines = res.routines || state.routines;
        rHeader();
        toast(`Saved routine “${name.trim()}” (${res.steps} steps)`);
      } catch (e) { toast(e.message, true); }
    },
    async 'rule-toggle'(rSlug, on) {
      try {
        const res = await apiJSON('/api/rules/toggle', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ name: rSlug, enabled: on === '1' }),
        });
        state.rules = res.rules || state.rules;
        rSystemsView();
        toast(`Rule ${rSlug} ${on === '1' ? 'enabled' : 'disabled'}`);
      } catch (e) { toast(e.message, true); }
    },
    async 'rule-test'(rSlug) {
      if (!await planner.ask({heading:'Run rule now?',detail:'This will control real devices.',note:rSlug,action:'Run rule'})) return;
      try {
        const res = await apiJSON('/api/rules/test', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ name: rSlug }),
        });
        toast(`Triggered rule “${res.fired || rSlug}”`);
      } catch (e) { toast(e.message, true); }
    },
    async adt(mode) {
      const args = mode === 'disarm' ? ['adt', 'disarm'] : ['adt', 'arm', mode];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async atv(slug, cmd) {
      const args = ['atv', cmd, slug];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async wpreset(spSlug, num) {
      const args = ['wiim', 'preset', spSlug, num];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async 'room-on'(rSlug) {
      const room = state.rooms.find(r => r.lutronSlug === rSlug);
      if (room) room.lights.forEach(ls => { state.levels[ls] = 100; });
      if (state.view === 'overview') rOverviewRooms();
      else if (state.view === 'rooms') rRoomsView();
      rLede();
      const args = ['lutron', 'light', 'on', rSlug];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async 'room-shades'(dir, rSlug) {
      const room = state.rooms.find(r => r.lutronSlug === rSlug);
      const lvl = dir === 'open' ? 100 : 0;
      if (room) room.shades.forEach(ss => { state.levels[ss] = lvl; });
      if (state.view === 'overview') rOverviewRooms();
      else if (state.view === 'rooms') rRoomsView();
      const args = ['lutron', 'shade', dir, rSlug];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },

    fav(fKey) {
      if (state.favRooms.has(fKey)) state.favRooms.delete(fKey);
      else state.favRooms.add(fKey);
      persistPrefs();
      if (state.view === 'overview') rOverviewRooms();
      else if (state.view === 'rooms') rRoomsView();
    },
    async 'room-off'(rSlug) {
      const room = state.rooms.find(r => r.lutronSlug === rSlug);
      if (room) room.lights.forEach(ls => { state.levels[ls] = 0; });
      if (state.view === 'overview') rOverviewRooms();
      else if (state.view === 'rooms') rRoomsView();
      rLede();
      const args = ['lutron', 'light', 'off', rSlug];
      toast(`hctl ${args.join(' ')}`);
      await hctlExec(args);
    },

    async routine(rtSlug) {
      state.runningRoutine = rtSlug; rHeader();
      try {
        const headers = { 'Content-Type': 'application/json' };
        if (state.revisions[rtSlug]) headers['If-Match'] = state.revisions[rtSlug];
        const res = await apiJSON('/api/routines/run', { method: 'POST', headers, body: JSON.stringify({ name: rtSlug }) });
        toast(`hctl routines run ${rtSlug}${res.ok ? '' : ' (partial)'}`, !res.ok);
        boot(true);
      } catch (e) { toast(`routine ${rtSlug} — ${e.message}`, true); }
      finally { state.runningRoutine = null; rHeader(); }
    },

    cam(op, val) {
      if (op === 'view') { state.camId = val; state.camURL = ''; loadCamera(val); }
      else loadCamera(state.camId);
    },

    arm(id) {
      state.armId = id; rDoors();
      clearTimeout(armTimer);
      armTimer = setTimeout(() => { state.armId = null; rDoors(); }, 5000);
    },
    disarm() { state.armId = null; clearTimeout(armTimer); rDoors(); },
    async confirm(id) {
      const d = state.doors.find(x => x.id === id);
      state.armId = null; clearTimeout(armTimer); rDoors();
      if (!d) return;
      if (d.kind === 'cco') {
        const args = ['lutron', 'cco', 'trigger', d.slug];
        toast(`hctl ${args.join(' ')}`);
        await hctlExec(args);
        const curCam = state.cams.find(c => c.id === state.camId);
        if (d.slug.includes('gate') && curCam?.source === 'ring') setTimeout(() => loadCamera(state.camId), 2500);
      } else {
        const verb = d.status === 'locked' ? 'unlock' : 'lock';
        const args = ['august', verb, d.slug];
        toast(`hctl ${args.join(' ')}`);
        await hctlExec(args);
        d.status = verb === 'lock' ? 'locked' : 'unlocked';
        rDoors(); rLede();
      }
    },

    async ptemp(body, delta) {
      if (!state.pool) return;
      const key = body === 'pool' ? 'pool_set_point' : 'spa_set_point';
      const next = Math.max(50, Math.min(104, (parseInt(state.pool[key] || '84', 10) || 84) + Number(delta)));
      state.pool[key] = String(next); rPool();
      const args = ['pool', 'temp', body, String(next)];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async ppump(body) {
      if (!state.pool) return;
      const key = body === 'pool' ? 'pool_pump' : 'spa_pump';
      state.pool[key] = !state.pool[key]; rPool();
      const args = ['pool', 'pump', body, state.pool[key] ? 'on' : 'off'];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async pheater(body) {
      if (!state.pool) return;
      const key = body === 'pool' ? 'pool_heater' : 'spa_heater';
      const nextOn = !state.pool[key] || state.pool[key] === 'off';
      state.pool[key] = nextOn ? 'heating' : 'off'; rPool();
      const args = ['pool', 'heater', body, nextOn ? 'on' : 'off'];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async psw(kind, itemSlug) {
      if (!state.pool) return;
      const list = kind === 'light' ? (state.pool.lights || []) : (state.pool.auxes || []);
      const item = list.find(x => x.slug === itemSlug);
      if (!item) return;
      item.on = !item.on; rPool();
      const args = kind === 'light' ? ['pool', 'light', item.on ? 'on' : 'off', item.slug] : ['pool', 'aux', item.slug, item.on ? 'on' : 'off'];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async pscene(scSlug) {
      const args = ['pool', 'scene', scSlug];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },

    async mtemp(zSlug, delta) {
      const z = (state.climate?.zones || []).find(x => x.slug === zSlug);
      if (!z) return;
      const { isCool, daySp, curSp, setback } = zoneDisplay(z);
      const base = setback ? daySp : curSp;
      const next = Math.max(58, Math.min(84, base + Number(delta)));
      z.setpoint = next; z.on = true;
      if (isCool) { z.cool_setpoint = next; z.schedule_cool_on = false; }
      else { z.heat_setpoint = next; z.schedule_heat_on = false; }
      if (state.view === 'overview') rOverviewRooms();
      else if (state.view === 'rooms') rRoomsView();
      else if (state.view === 'systems') rSystemsView();
      const args = ['messana', 'set', zSlug, String(next)];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async msched(zSlug, mode = 'on') {
      const z = (state.climate?.zones || []).find(x => x.slug === zSlug);
      if (!z) return;
      const enable = mode !== 'off';
      if (z.season === 'cooling') z.schedule_cool_on = enable; else z.schedule_heat_on = enable;
      if (state.view === 'overview') rOverviewRooms();
      else if (state.view === 'rooms') rRoomsView();
      else if (state.view === 'systems') rSystemsView();
      const args = ['messana', 'schedule', enable ? 'on' : 'off', zSlug];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },

    async wplay(spSlug) {
      const sp = state.speakers.find(s => s.slug === spSlug);
      const playing = sp?.status?.state === 'play';
      if (sp) sp.status = { ...(sp.status || {}), state: playing ? 'pause' : 'play' };
      if (state.view === 'overview') rOverviewRooms();
      else if (state.view === 'rooms') rRoomsView();
      const args = ['wiim', playing ? 'pause' : 'play', spSlug];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async wmem(leaderSlug, memSlug, add) {
      const args = add === '1' ? ['wiim', 'group', leaderSlug, memSlug] : ['wiim', 'ungroup', memSlug];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },

    async c4src(roomSlug, srcSlug) {
      state.c4Status = { ...(state.c4Status || { volume: 50, muted: false }), power: true };
      if (state.view === 'overview') rOverviewRooms(); else if (state.view === 'rooms') rRoomsView();
      const args = ['c4', 'room', roomSlug, 'source', srcSlug];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async c4off(roomSlug) {
      state.c4Status = { ...(state.c4Status || { volume: 50, muted: false }), power: false };
      if (state.view === 'overview') rOverviewRooms(); else if (state.view === 'rooms') rRoomsView();
      const args = ['c4', 'room', roomSlug, 'off'];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async c4mute(roomSlug) {
      const next = !(state.c4Status?.muted);
      state.c4Status = { ...(state.c4Status || { power: true, volume: 50 }), muted: next };
      if (state.view === 'overview') rOverviewRooms(); else if (state.view === 'rooms') rRoomsView();
      const args = ['c4', 'room', roomSlug, next ? 'mute' : 'unmute'];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },

    async kefpwr(kSlug, mode) {
      const k = state.kef.find(x => x.slug === kSlug);
      if (k) k.power = mode === 'on' ? 'on' : 'standby';
      if (state.view === 'overview') rOverviewRooms(); else if (state.view === 'rooms') rRoomsView();
      const args = ['kef', mode, kSlug];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async kefmute(kSlug) {
      const k = state.kef.find(x => x.slug === kSlug);
      const next = !(k?.muted);
      if (k) k.muted = next;
      if (state.view === 'overview') rOverviewRooms(); else if (state.view === 'rooms') rRoomsView();
      const args = ['kef', next ? 'mute' : 'unmute', kSlug];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async kefsrc(kSlug, src) {
      const k = state.kef.find(x => x.slug === kSlug);
      if (k) { k.source = src; k.power = 'on'; }
      if (state.view === 'overview') rOverviewRooms(); else if (state.view === 'rooms') rRoomsView();
      const args = ['kef', 'source', kSlug, src];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },

    async avrpwr(aSlug, mode) {
      const r = state.avr.find(x => x.slug === aSlug);
      if (r) r.power = mode === 'on' ? 'on' : 'standby';
      if (state.view === 'systems') rSystemsView();
      const args = ['avr', mode, aSlug];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async avrmute(aSlug) {
      const r = state.avr.find(x => x.slug === aSlug);
      const next = !(r?.muted);
      if (r) r.muted = next;
      if (state.view === 'systems') rSystemsView();
      const args = ['avr', next ? 'mute' : 'unmute', aSlug];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
    async avrsrc(aSlug, code) {
      const r = state.avr.find(x => x.slug === aSlug);
      if (r) { r.source_code = code; r.power = 'on'; }
      if (state.view === 'systems') rSystemsView();
      const args = ['avr', 'source', aSlug, code];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },

    wfilt(f) { state.wallFilter = f; rCamerasView(); },
    wcols(n) {
      state.wallCols = Number(n) || 3;
      const g = $('.wall-grid');
      if (g) g.className = `wall-grid cols-${state.wallCols}`;
      document.querySelectorAll('[data-a^="wcols|"]').forEach(b => b.classList.toggle('on', b.dataset.a === `wcols|${state.wallCols}`));
    },
    'wall-refresh'() { state.offCams.clear(); saveOffCams(); rCamerasView(); },
    'wall-stream-all'() {
      wallLaunchSeq = 0;
      for (const cam of filteredWallCams()) {
        const cur = state.wallPeers.get(cam.id);
        if (!cur || cur.standby) { stopWallTile(cam.id); launchWallTile(cam, true); }
      }
    },
    wpin(camSlug, camId) {
      if (state.pinCams.has(camSlug)) state.pinCams.delete(camSlug);
      else state.pinCams.add(camSlug);
      persistPrefs();
      const cam = state.cams.find(c => c.id === camId);
      const btn = document.querySelector(`[data-a="wpin|${CSS.escape(camSlug)}|${CSS.escape(camId)}"]`);
      const pinned = state.pinCams.has(camSlug);
      if (btn) { btn.classList.toggle('on', pinned); btn.textContent = pinned ? '★' : '☆'; }
      if (pinned && cam) { stopWallTile(camId); connectWallTile(cam); }
    },
    'wtile-ref'(camId) {
      const cam = state.cams.find(c => c.id === camId);
      if (!cam) return;
      state.offCams.delete(cam.slug); saveOffCams();
      stopWallTile(camId);
      connectWallTile(cam).then(() => { if (state.spotlightId === camId) openSpotlight(camId); });
    },
    spotlight(camId) { openSpotlight(camId); },
    'lb-close'() { closeSpotlight(); },
    async 'lb-gate'(gateSlug) {
      const btn = $('#lb-gate-btn');
      if (btn && !btn.classList.contains('confirm')) {
        btn.classList.add('confirm'); const orig = btn.textContent; btn.textContent = 'Confirm open';
        setTimeout(() => { if (btn.isConnected) { btn.classList.remove('confirm'); btn.textContent = orig; } }, 5000);
        return;
      }
      if (btn) btn.classList.remove('confirm');
      const args = ['lutron', 'cco', 'trigger', gateSlug];
      toast(`hctl ${args.join(' ')}`); await hctlExec(args);
    },
  };

  /* ---------- Drag & Drop Room Card Reordering (Desktop + Touch) ---------- */
  let dragKey = null, dropTargetKey = null, dropAfter = false;
  function clearDropIndicators() {
    document.querySelectorAll('.room-card.drop-before,.room-card.drop-after,.room-card.dragging')
      .forEach(el => el.classList.remove('drop-before', 'drop-after', 'dragging'));
  }
  function commitRoomReorder(srcKey, tgtKey, after) {
    if (!srcKey || !tgtKey || srcKey === tgtKey) return;
    const curKeys = sortRoomsByOrder(state.rooms, DEFAULT_FAVS).map(r => r.key);
    const fromIdx = curKeys.indexOf(srcKey);
    if (fromIdx >= 0) curKeys.splice(fromIdx, 1);
    let toIdx = curKeys.indexOf(tgtKey);
    if (toIdx < 0) toIdx = curKeys.length;
    else if (after) toIdx += 1;
    curKeys.splice(toIdx, 0, srcKey);
    state.roomOrder = curKeys;
    persistPrefs();
    if (state.view === 'overview') rOverviewRooms();
    else if (state.view === 'rooms') rRoomsView();
  }
  function updateDropTarget(card, clientY) {
    if (!card || card.dataset.roomKey === dragKey) return;
    const rect = card.getBoundingClientRect();
    const after = (clientY - rect.top) > rect.height / 2;
    if (dropTargetKey !== card.dataset.roomKey || dropAfter !== after) {
      document.querySelectorAll('.room-card.drop-before,.room-card.drop-after')
        .forEach(el => el.classList.remove('drop-before', 'drop-after'));
      dropTargetKey = card.dataset.roomKey;
      dropAfter = after;
      card.classList.add(after ? 'drop-after' : 'drop-before');
    }
  }

  document.addEventListener('dragstart', e => {
    const handle = e.target.closest('.room-top[draggable]');
    if (!handle || e.target.closest('button,input,select')) { e.preventDefault(); return; }
    const card = handle.closest('.room-card');
    if (!card) return;
    dragKey = card.dataset.roomKey;
    card.classList.add('dragging');
    e.dataTransfer.effectAllowed = 'move';
    e.dataTransfer.setData('text/plain', dragKey);
    const rect = card.getBoundingClientRect();
    try { e.dataTransfer.setDragImage(card, Math.min(rect.width / 2, 120), 24); } catch {}
  });

  document.addEventListener('dragover', e => {
    if (!dragKey) return;
    const card = e.target.closest('.room-card');
    if (!card || card.dataset.roomKey === dragKey) return;
    e.preventDefault();
    e.dataTransfer.dropEffect = 'move';
    updateDropTarget(card, e.clientY);
  });

  document.addEventListener('drop', e => {
    if (!dragKey || !dropTargetKey || dragKey === dropTargetKey) return;
    e.preventDefault();
    const s = dragKey, t = dropTargetKey, a = dropAfter;
    clearDropIndicators();
    dragKey = dropTargetKey = null;
    commitRoomReorder(s, t, a);
  });

  document.addEventListener('dragend', () => {
    clearDropIndicators();
    dragKey = dropTargetKey = null;
  });

  // Touch reordering on iPhone/iPad via press-and-hold on a room header.
  let touchTimer = null, touchActive = false, touchStartY = 0;
  document.addEventListener('touchstart', e => {
    if (e.touches.length !== 1) return;
    const handle = e.target.closest('.room-top[draggable]');
    if (!handle || e.target.closest('button,input,select')) return;
    const card = handle.closest('.room-card');
    if (!card) return;
    touchStartY = e.touches[0].clientY;
    touchTimer = setTimeout(() => {
      touchActive = true;
      dragKey = card.dataset.roomKey;
      card.classList.add('dragging');
      if (navigator.vibrate) try { navigator.vibrate(12); } catch {}
    }, 220);
  }, { passive: true });

  document.addEventListener('touchmove', e => {
    if (!touchActive) {
      if (touchTimer && Math.abs(e.touches[0].clientY - touchStartY) > 10) { clearTimeout(touchTimer); touchTimer = null; }
      return;
    }
    e.preventDefault();
    const t = e.touches[0];
    const el = document.elementFromPoint(t.clientX, t.clientY);
    const card = el?.closest('.room-card');
    if (card) updateDropTarget(card, t.clientY);
  }, { passive: false });

  document.addEventListener('touchend', () => {
    if (touchTimer) { clearTimeout(touchTimer); touchTimer = null; }
    if (!touchActive) return;
    touchActive = false;
    const s = dragKey, t = dropTargetKey, a = dropAfter;
    clearDropIndicators();
    dragKey = dropTargetKey = null;
    commitRoomReorder(s, t, a);
  });

  /* ---------- Events & Theme ---------- */
  document.addEventListener('click', e => {
    const btn = e.target.closest('[data-a]');
    if (!btn || btn.disabled) return;
    const [act, ...rest] = btn.dataset.a.split('|');
    if (actions[act]) actions[act](...rest);
  });

  document.addEventListener('input', e => {
    if (e.target.id === 'room-search') {
      state.roomQuery = e.target.value;
      const pos = e.target.selectionStart;
      rRoomsView();
      const el = $('#room-search');
      if (el) { el.focus(); el.setSelectionRange(pos, pos); }
      return;
    }
    const sl = e.target.closest('[data-sl]');
    if (!sl) return;
    const v = Number(sl.value);
    sl.style.setProperty('--v', v + '%');
    sl.nextElementSibling.textContent = fmtVal(sl.dataset.kind, v);
  });

  document.addEventListener('change', async e => {
    if (e.target.id === 'mg-zone-select') {
      state.mGraph.zones = [e.target.value];
      loadMessanaHistory();
      return;
    }
    const sl = e.target.closest('[data-sl]');
    if (!sl) return;
    const v = Number(sl.value), kind = sl.dataset.sl, target = sl.dataset.slug;
    let args;
    if (kind === 'lutron-light') {
      state.levels[target] = v; args = ['lutron', 'light', 'set', target, String(v)]; rLede();
    } else if (kind === 'lutron-shade') {
      state.levels[target] = v; args = ['lutron', 'shade', 'set', target, String(v)];
    } else if (kind === 'wiim-vol') {
      const sp = state.speakers.find(s => s.slug === target);
      if (sp) sp.status = { ...(sp.status || {}), volume: v };
      args = ['wiim', 'vol', target, String(v)];
    } else if (kind === 'c4-vol') {
      if (state.c4Status) state.c4Status.volume = v;
      args = ['c4', 'room', target, 'vol', String(v)];
    } else if (kind === 'kef-vol') {
      const k = state.kef.find(x => x.slug === target);
      if (k) k.volume = v;
      args = ['kef', 'vol', target, String(v)];
    } else if (kind === 'avr-vol') {
      const r = state.avr.find(x => x.slug === target);
      if (r) r.volume = v;
      args = ['avr', 'vol', target, String(v)];
    }
    if (args) { toast(`hctl ${args.join(' ')}`); try { await hctlExec(args); } catch {} }
  });

  function currentTheme() { return document.documentElement.dataset.theme === 'dark' ? 'dark' : 'light'; }
  function applyTheme(theme, persist = false) {
    document.documentElement.dataset.theme = theme;
    if (persist) { try { localStorage.setItem(THEME_KEY, theme); } catch {} }
    document.querySelector('meta[name=theme-color]')?.setAttribute('content', theme === 'dark' ? '#131210' : '#F6F3EE');
    const btn = $('#btn-theme');
    if (btn) {
      const dark = theme === 'dark';
      btn.title = dark ? 'Switch to light mode' : 'Switch to dark mode';
      btn.setAttribute('aria-label', btn.title);
      btn.innerHTML = dark
        ? ico('<circle cx="12" cy="12" r="4"/><path d="M12 2v2M12 20v2M4.93 4.93l1.41 1.41M17.66 17.66l1.41 1.41M2 12h2M20 12h2M4.93 19.07l1.41-1.41M17.66 6.34l1.41-1.41"/>')
        : ico('<path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/>');
    }
  }
  $('#btn-theme').addEventListener('click', () => applyTheme(currentTheme() === 'dark' ? 'light' : 'dark', true));
  try { matchMedia('(prefers-color-scheme: dark)').addEventListener('change', e => { if (!localStorage.getItem(THEME_KEY)) applyTheme(e.matches ? 'dark' : 'light', false); }); } catch {}
  applyTheme(currentTheme(), false);

  $('#btn-refresh').addEventListener('click', () => state.view === 'cameras' ? rCamerasView() : boot(true));
  $('#lightbox').addEventListener('click', e => { if (e.target.id === 'lightbox') closeSpotlight(); });
  document.addEventListener('keydown', e => { if (e.key === 'Escape' && state.spotlightId) closeSpotlight(); });
  $('#auth-form').addEventListener('submit', async e => {
    e.preventDefault();
    state.token = $('#auth-input').value.trim();
    if (!state.token) return;
    localStorage.setItem(TOKEN_KEY, state.token);
    await boot(false);
  });

  function tickClock() { $('#clock').textContent = new Date().toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' }); }
  window.addEventListener('beforeunload', () => { stopNestWebRTC(); stopWallStreams(); });
  tickClock();
  setInterval(tickClock, 15000);
  setInterval(refreshHA, 8000);
  document.addEventListener('visibilitychange', refreshHA);
  const planner = createPlanner({ state, apiJSON, toast, esc, haDevice, haDevices, haStale, haName, haIcon, refreshHA, rHeader, setView });
  boot(false);
})();
