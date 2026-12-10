// @ts-nocheck -- plain browser JS served as-is by the core
// dreame-page: the vacuums of this system (overview, remove) and, inside the
// "Gerät hinzufügen" dialog, the two ways to add one (dreame-add-page): search
// the local network, or sign in to a cloud account: the Dreame app (Dreamehome,
// the vacuum is then controlled through the Dreame cloud) or Mi Home (only to
// read address and token for the local way). The plugin validates everything
// again; DOM is built with createElement/textContent only. The page never sees
// a token: the cloud login keeps the tokens in the plugin and hands out a
// session ID; the password is sent once and dropped.
const PLUGIN_ID = 'dreame';
const REFRESH_MS = 5000;
const REGIONS = ['de', 'cn', 'us', 'sg', 'ru', 'i2']; // Mi Home
const DREAME_REGIONS = ['eu', 'cn', 'us', 'ru', 'sg', 'kr', 'by']; // Dreame app

let texts = {};

// Texts: window.smarthome.t first (in the sandboxed iframe of an installed
// plugin the core answers with the plugin's own translations); the
// config-schema fetch is only a fallback outside the sandbox, where the page
// can reach /api. Inside the sandbox the page has an opaque origin and the
// fetch simply fails.
const viaCore = (key) => {
  const t = window.smarthome && window.smarthome.t;
  if (typeof t !== 'function') return undefined;
  try {
    const v = t(key);
    return v && v !== key ? v : undefined;
  } catch {
    return undefined;
  }
};

async function loadTexts() {
  if (viaCore('dreame.ui.refresh') !== undefined) return; // the core translates
  try {
    const res = await fetch(`/api/v1/admin/plugins/${PLUGIN_ID}/config-schema`, { credentials: 'same-origin' });
    if (!res.ok) return;
    const tr = (await res.json()).translations || {};
    const lang = (document.documentElement.lang || 'de').slice(0, 2);
    texts = { ...(tr.de || {}), ...(tr[lang] || {}) };
  } catch {
    texts = {};
  }
}

function tr(key, params) {
  let msg = viaCore(key);
  if (msg === undefined) msg = texts[key];
  if (msg === undefined) msg = key;
  if (params) msg = msg.replace(/\{(\w+)\}/g, (whole, name) => (name in params ? String(params[name]) : whole));
  return msg;
}

const call = (action, payload) => window.smarthome.pluginAction(PLUGIN_ID, action, payload || {});

/** The plugin's own error code ("plugin_no_answer" -> "no_answer"). */
function errorCode(e) {
  const code = e && e.code ? String(e.code) : '';
  return code.startsWith('plugin_') ? code.slice('plugin_'.length) : code;
}

/** A translated text, or undefined if there is none (tr itself falls back to the key). */
function lookup(key, params) {
  const v = tr(key, params);
  return v === key ? undefined : v;
}

/**
 * The text of an error. provider ('dreamehome' | 'xiaomi') picks the wording of the
 * cloud errors. The plugin's messages for login_failed and cloud_unreachable end in a
 * parenthesis with a short safe detail ("code 70016", "step 2, timeout"); it is shown
 * next to the translated text.
 */
function errorText(e, provider) {
  const code = errorCode(e);
  const message = e && e.message ? String(e.message) : '';
  const paren = (/\(([^()]*)\)\s*$/.exec(message) || [])[1];
  const detail = paren ? ` (${paren})` : '';
  const dh = provider === 'dreamehome';
  let msg;
  if (code === 'login_failed') {
    msg = dh ? lookup('dreame.err.login_failed.dreamehome', { detail }) : lookup('dreame.err.login_failed.xiaomi', { detail });
  } else if (code === 'cloud_unreachable') {
    msg = dh ? lookup('dreame.err.cloud_unreachable.dreamehome', { detail }) : lookup('dreame.err.cloud_unreachable.xiaomi', { detail });
  } else if (code === 'cloud_unexpected') {
    // the server's message is a fixed, safe text ("unexpected answer in step 2 (...)"); shown as plain text
    msg = message
      ? (dh ? lookup('dreame.err.cloud_unexpected.dreamehome', { detail: message }) : lookup('dreame.err.cloud_unexpected.xiaomi', { detail: message }))
      : lookup('dreame.err.cloud_error');
  }
  if (msg !== undefined) return msg;
  const known = code ? lookup(`dreame.err.${code}`) : undefined;
  if (known !== undefined) return known;
  return message || String(e);
}

/** Enter in a text field of box runs fn (no form submit in the sandbox). */
function onEnter(box, fn) {
  box.addEventListener('keydown', (ev) => {
    if (ev.key === 'Enter' && ev.target && ev.target.tagName === 'INPUT') {
      ev.preventDefault();
      fn();
    }
  });
}

const validToken = (s) => /^[0-9a-fA-F]{32}$/.test(String(s).trim());

function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  Object.assign(node, props);
  node.append(...children);
  return node;
}

function button(label, onClick, className = '') {
  const b = el('button', { type: 'button', textContent: label, className });
  b.addEventListener('click', onClick);
  return b;
}

const style = `
  :host { display: block; padding: 1rem; font-family: inherit; }
  h3 { margin: 1rem 0 .5rem; font-size: 1rem; }
  section { border: 1px solid var(--color-border, #8884); border-radius: .5rem; padding: .75rem; margin-block: .75rem; }
  .row { display: flex; flex-wrap: wrap; gap: .5rem; align-items: center; }
  .meta { color: var(--color-text-muted, #888); font-size: .85rem; }
  .error { color: var(--color-problem, #c00); }
  .badge { display: inline-block; padding: .05rem .5rem; border-radius: 999px; border: 1px solid var(--color-border, #8884); font-size: .8rem; }
  .badge.cloud { border-color: var(--color-accent, #0c625c); color: var(--color-accent, #0c625c); }
  .ok { color: var(--color-accent, #080); }
  .notice { border: 1px solid var(--color-warn, #b80); border-radius: .5rem; padding: .6rem .75rem; background: color-mix(in srgb, var(--color-warn, #b80) 15%, transparent); }
  .table-wrap { overflow-x: auto; }
  table { border-collapse: collapse; width: 100%; }
  th, td { text-align: left; padding: .35rem .6rem; border-bottom: 1px solid var(--color-border, #8883); white-space: nowrap; }
  tr.known { opacity: .55; }
  td.actions { display: flex; gap: .5rem; align-items: center; }
  label.field { display: grid; gap: .35rem; margin-block: .6rem; max-width: 28rem; }
  input, select {
    font: inherit; padding: var(--space-2, .5rem) var(--space-3, .75rem); min-height: var(--control-height, 2.5rem); box-sizing: border-box;
    border-radius: var(--radius-m, .625rem); border: 1px solid var(--color-border, #8884);
    background: var(--color-surface-raised, #fff); color: var(--color-text, inherit); max-width: 100%;
  }
  input[aria-invalid="true"] { border-color: var(--color-problem, #c00); }
  input:focus-visible, select:focus-visible { outline: 2px solid var(--color-accent, #0c625c); outline-offset: 1px; }
  button {
    font: inherit; font-weight: 600; cursor: pointer; padding: var(--space-1, .25rem) var(--space-3, .75rem); min-height: 2rem;
    border-radius: var(--radius-m, .625rem); border: 1px solid var(--color-border, #8884);
    background: var(--color-surface-raised, #fff); color: var(--color-text, inherit);
  }
  button:focus-visible { outline: 2px solid var(--color-accent, #0c625c); outline-offset: 2px; }
  button:disabled { opacity: .55; cursor: default; }
  button.primary, button.danger { min-height: var(--control-height, 2.5rem); padding-inline: var(--space-4, 1rem); border-color: transparent; }
  button.primary { background: var(--color-accent, #0c625c); color: var(--color-accent-text, #fff); }
  button.danger { background: var(--color-problem, #c0392b); color: #fff; }
`;

const collator = new Intl.Collator(undefined, { sensitivity: 'base', numeric: true });

function messageNodes(message) {
  if (!message) return [];
  return [el('p', { className: message.kind, role: message.kind === 'error' ? 'alert' : 'status', textContent: message.text })];
}

/** IPv4 numerically (192.168.1.3 before 192.168.1.20); anything else as text. */
function compareIP(a, b) {
  const pa = String(a).split('.').map(Number);
  const pb = String(b).split('.').map(Number);
  if (pa.length === 4 && pb.length === 4 && [...pa, ...pb].every(Number.isInteger)) {
    for (let i = 0; i < 4; i++) if (pa[i] !== pb[i]) return pa[i] - pb[i];
    return 0;
  }
  return String(a) < String(b) ? -1 : String(a) > String(b) ? 1 : 0;
}

class DreamePage extends HTMLElement {
  data = null; // {vacuums, storage}
  message = null;
  confirmDID = null;

  async connectedCallback() {
    this.attachShadow({ mode: 'open' });
    await loadTexts();
    await this.refresh();
    this.timer = setInterval(() => this.refresh(true), REFRESH_MS);
  }

  disconnectedCallback() {
    clearInterval(this.timer);
  }

  async refresh(quiet = false) {
    try {
      this.data = await call('list');
      if (!quiet) this.message = this.message && this.message.kind === 'ok' ? this.message : null;
    } catch (e) {
      if (!quiet) this.message = { kind: 'error', text: `${tr('dreame.ui.error')}: ${errorText(e)}` };
    }
    this.render();
  }

  render() {
    const parts = [el('style', { textContent: style }), ...messageNodes(this.message)];
    if (this.data) parts.push(this.table([...this.data.vacuums].sort((a, b) => collator.compare(a.name, b.name) || collator.compare(a.did, b.did))));
    parts.push(el('p', {}, button(tr('dreame.ui.refresh'), () => this.refresh())));
    this.shadowRoot.replaceChildren(...parts);
  }

  table(list) {
    if (list.length === 0) return el('p', { className: 'meta', textContent: tr('dreame.ui.empty') });
    const th = (k) => el('th', { textContent: tr(k) });
    const rows = list.map((v) => {
      const online = v.online === null || v.online === undefined ? tr('dreame.ui.online.unknown') : tr(v.online ? 'dreame.ui.online.yes' : 'dreame.ui.online.no');
      const cloud = v.kind === 'dreamehome';
      const status = [online, v.needs_login ? tr('dreame.ui.needs_login') : '', v.not_in_account ? tr('dreame.ui.not_in_account') : '',
        v.save_error ? tr('dreame.ui.save_error') : '', v.shadowed ? tr('dreame.ui.shadowed') : ''].filter(Boolean).join(' · ');
      const kind = el('span', { className: cloud ? 'badge cloud' : 'badge', textContent: cloud ? tr('dreame.ui.kind.dreamehome') : tr('dreame.ui.kind.local') });
      const stored = cloud ? tr('dreame.ui.account_saved') : tr('dreame.ui.token_set');
      return el('tr', {}, el('td', { textContent: v.name }), el('td', { textContent: v.model || '' }), el('td', {}, kind), el('td', { textContent: v.host || '–' }),
        el('td', { textContent: status }), el('td', { textContent: `${tr(`dreame.ui.source.${v.source}`)} · ${stored}` }),
        el('td', { className: 'actions' }, ...this.actionsOf(v)));
    });
    return el('div', { className: 'table-wrap' }, el('table', {},
      el('thead', {}, el('tr', {}, th('dreame.ui.col.name'), th('dreame.ui.col.model'), th('dreame.ui.col.kind'), th('dreame.ui.col.host'), th('dreame.ui.col.status'), th('dreame.ui.col.source'), el('th'))),
      el('tbody', {}, ...rows)));
  }

  actionsOf(v) {
    if (v.source === 'config') return [el('span', { className: 'meta', textContent: tr('dreame.ui.in_config') })];
    if (this.confirmDID === v.did) {
      return [el('span', { textContent: tr('dreame.ui.remove_confirm', { name: v.name }) + (v.kind === 'dreamehome' ? ` ${tr('dreame.ui.remove_cloud_hint')}` : '') }),
        button(tr('dreame.ui.remove_yes'), () => this.remove(v), 'danger'),
        button(tr('dreame.ui.remove_no'), () => { this.confirmDID = null; this.render(); })];
    }
    return [button(tr('dreame.ui.redetect'), () => this.redetect(v)),
      button(tr('dreame.ui.remove'), () => { this.confirmDID = v.did; this.render(); })];
  }

  async redetect(v) {
    this.message = null;
    try {
      await call('redetect', { did: v.did });
      this.message = { kind: 'ok', text: tr('dreame.ui.redetected', { name: v.name }) };
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    await this.refresh(true);
  }

  async remove(v) {
    this.confirmDID = null;
    this.message = null;
    try {
      await call('remove', { did: v.did });
      this.message = { kind: 'ok', text: tr('dreame.ui.removed', { name: v.name }) };
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    await this.refresh(true);
  }
}

if (!customElements.get('dreame-page')) customElements.define('dreame-page', DreamePage);

/** The "Gerät hinzufügen" dialog: search the network, or sign in to the cloud account. */
class DreameAddPage extends HTMLElement {
  message = null;
  found = null; // null: not searched yet
  searching = false;
  sel = null; // the found device being taken over: {ip, did, name, token, error}
  cloud = { provider: 'dreamehome', username: '', password: '', region: 'eu' };
  cloudBusy = false;
  cloudResult = null; // {session, vacuums} or {verification: url}
  busy = false;

  async connectedCallback() {
    this.attachShadow({ mode: 'open' });
    await loadTexts();
    this.render();
  }

  // --- way 1: search the local network ---

  async scan() {
    this.searching = true;
    this.message = null;
    this.render();
    try {
      this.found = await call('discover');
    } catch (e) {
      this.found = [];
      this.message = { kind: 'error', text: errorText(e) };
    }
    this.searching = false;
    this.render();
  }

  localSection() {
    const scan = button(tr('dreame.add.scan'), () => this.scan(), 'primary');
    scan.disabled = this.searching || this.busy;
    const kids = [el('h3', { textContent: tr('dreame.add.local_title') }), el('p', { className: 'meta', textContent: tr('dreame.add.local_hint') }), el('div', { className: 'row' }, scan)];
    if (this.searching) kids.push(el('p', { role: 'status', textContent: tr('dreame.add.scanning') }));
    if (this.found && !this.searching) {
      if (this.found.length === 0) kids.push(el('p', { className: 'meta', textContent: tr('dreame.add.found_empty') }));
      else {
        const th = (k) => el('th', { textContent: tr(k) });
        const rows = [...this.found].sort((a, b) => compareIP(a.ip, b.ip)).map((d) => {
          const act = d.known ? el('span', { className: 'meta', textContent: tr('dreame.add.known') }) : button(tr('dreame.add.use'), () => this.use(d));
          return el('tr', { className: d.known ? 'known' : '' }, el('td', { textContent: d.ip }), el('td', { textContent: d.did }),
            el('td', { textContent: [d.model, d.name].filter(Boolean).join(' · ') }), el('td', {}, act));
        });
        kids.push(el('div', { className: 'table-wrap' }, el('table', {},
          el('thead', {}, el('tr', {}, th('dreame.add.col.ip'), th('dreame.add.col.did'), th('dreame.add.col.model'), el('th'))),
          el('tbody', {}, ...rows))));
      }
    }
    if (this.sel) kids.push(this.selForm());
    return el('section', {}, ...kids);
  }

  use(d) {
    this.sel = { ip: d.ip, did: d.did, name: '', token: '', error: '' };
    this.message = null;
    this.render();
  }

  selForm() {
    const s = this.sel;
    const name = el('input', { type: 'text', value: s.name, maxLength: 64, autocomplete: 'off', placeholder: 'Dreame' });
    const token = el('input', { type: 'password', value: s.token, autocomplete: 'off', spellcheck: false, placeholder: '0123456789abcdef0123456789abcdef' });
    name.disabled = token.disabled = this.busy;
    name.addEventListener('input', () => { s.name = name.value; });
    token.addEventListener('input', () => { s.token = token.value; });
    const kids = [
      el('h3', { textContent: `${s.ip} (${s.did})` }),
      el('label', { className: 'field' }, el('span', { className: 'meta', textContent: tr('dreame.add.name') }), name),
      el('label', { className: 'field' }, el('span', { className: 'meta', textContent: tr('dreame.add.token') }), token,
        el('span', { className: 'meta', textContent: tr('dreame.add.token_hint') })),
    ];
    if (s.error) kids.push(el('p', { className: 'error', role: 'alert', textContent: s.error }));
    const submit = button(tr('dreame.add.submit'), () => this.addLocal(), 'primary');
    submit.disabled = this.busy;
    kids.push(el('div', { className: 'row' }, submit, button(tr('dreame.add.cancel'), () => { this.sel = null; this.render(); })));
    // No form element: the sandbox forbids submitting; Enter in a field works like the button.
    const box = el('div', {}, ...kids);
    onEnter(box, () => this.addLocal());
    return box;
  }

  async addLocal() {
    const s = this.sel;
    if (!validToken(s.token)) {
      s.error = tr('dreame.add.val.token');
      this.render();
      return;
    }
    this.busy = true;
    s.error = '';
    this.render();
    try {
      const added = await call('add', { name: s.name.trim(), host: s.ip, token: s.token.trim() });
      this.message = { kind: 'ok', text: tr('dreame.add.success', { name: added.name }) };
      this.sel = null;
      this.busy = false;
      await this.scan();
      return;
    } catch (e) {
      s.error = errorText(e);
    }
    this.busy = false;
    this.render();
  }

  // --- way 2: the cloud account ---

  cloudSection() {
    const c = this.cloud;
    const dh = c.provider === 'dreamehome';
    const mk = (name, type, label, props = {}) => {
      const input = el('input', { type, value: c[name], autocomplete: type === 'password' ? 'current-password' : 'username', spellcheck: false, ...props });
      input.disabled = this.cloudBusy;
      input.addEventListener('input', () => { c[name] = input.value; });
      return el('label', { className: 'field' }, el('span', { className: 'meta', textContent: label }), input);
    };
    const provider = el('select', {},
      el('option', { value: 'dreamehome', textContent: tr('dreame.add.provider.dreamehome'), selected: dh }),
      el('option', { value: 'xiaomi', textContent: tr('dreame.add.provider.xiaomi'), selected: !dh }));
    provider.disabled = this.cloudBusy;
    provider.addEventListener('change', () => {
      c.provider = provider.value;
      c.region = c.provider === 'dreamehome' ? 'eu' : 'de';
      this.cloudResult = null;
      this.message = null;
      this.render();
    });
    const regions = dh
      ? DREAME_REGIONS.map((r) => el('option', { value: r, textContent: tr(`dreame.add.dregion.${r}`), selected: r === c.region }))
      : REGIONS.map((r) => el('option', { value: r, textContent: tr(`dreame.add.region.${r}`), selected: r === c.region }));
    const region = el('select', {}, ...regions);
    region.disabled = this.cloudBusy;
    region.addEventListener('change', () => { c.region = region.value; });
    const submit = button(this.cloudBusy ? tr('dreame.add.logging_in') : tr('dreame.add.login'), () => this.login(), 'primary');
    submit.disabled = this.cloudBusy;
    const form = el('div', {},
      el('label', { className: 'field' }, el('span', { className: 'meta', textContent: tr('dreame.add.provider') }), provider),
      el('p', { className: 'meta', textContent: tr('dreame.add.which_account') }),
      mk('username', 'text', dh ? tr('dreame.add.username.dreamehome') : tr('dreame.add.username.xiaomi')), mk('password', 'password', tr('dreame.add.password')),
      el('label', { className: 'field' }, el('span', { className: 'meta', textContent: tr('dreame.add.region') }), region), el('div', { className: 'row' }, submit));
    onEnter(form, () => this.login());
    const kids = [el('h3', { textContent: tr('dreame.add.cloud_title') }),
      el('p', { className: 'meta', textContent: dh ? tr('dreame.add.cloud_hint.dreamehome') : tr('dreame.add.cloud_hint.xiaomi') }), form];
    const r = this.cloudResult;
    if (r && r.verification !== undefined) {
      const note = el('p', { className: 'notice', role: 'status', textContent: tr('dreame.add.verification') });
      if (/^https:\/\//.test(r.verification)) {
        note.append(' ', el('a', { href: r.verification, target: '_blank', rel: 'noopener noreferrer', textContent: tr('dreame.add.verification_link') }));
      }
      kids.push(note);
    } else if (r) {
      if (r.reconnected && r.reconnected.length > 0) {
        kids.push(el('p', { className: 'ok', role: 'status', textContent: tr('dreame.add.reconnected', { names: r.reconnected.join(', ') }) }));
      }
      if (r.orphans && r.orphans.length > 0) {
        kids.push(el('p', { className: 'notice', role: 'alert', textContent: tr('dreame.add.account_switch', { names: r.orphans.join(', ') }) }));
      }
      if (r.vacuums.length === 0) kids.push(el('p', { className: 'meta', textContent: tr('dreame.add.cloud_empty') }));
      else {
        kids.push(el('h3', { textContent: tr('dreame.add.cloud_list') }));
        const rows = [...r.vacuums].sort((a, b) => collator.compare(a.name, b.name) || collator.compare(a.did, b.did)).map((v) => {
          const act = v.known ? el('span', { className: 'meta', textContent: tr('dreame.add.known') })
            : !v.has_token ? el('span', { className: 'meta', textContent: tr('dreame.add.cloud_no_token') })
              : button(tr('dreame.add.cloud_add'), () => this.addCloud(v), 'primary');
          const cells = [el('td', { textContent: v.name }), el('td', { textContent: v.model })];
          if (!r.dreamehome) cells.push(el('td', { textContent: v.ip || tr('dreame.add.cloud_no_ip') }));
          return el('tr', { className: v.known ? 'known' : '' }, ...cells, el('td', {}, act));
        });
        const th = (k) => el('th', { textContent: tr(k) });
        const head = [th('dreame.ui.col.name'), th('dreame.ui.col.model')];
        if (!r.dreamehome) head.push(th('dreame.add.col.ip'));
        kids.push(el('div', { className: 'table-wrap' }, el('table', {},
          el('thead', {}, el('tr', {}, ...head, el('th'))),
          el('tbody', {}, ...rows))));
      }
    }
    return el('section', {}, ...kids);
  }

  async login() {
    const c = this.cloud;
    const provider = c.provider;
    this.message = null;
    this.cloudResult = null;
    this.cloudBusy = true;
    this.render();
    try {
      const res = await call('cloud_login', { provider, username: c.username.trim(), password: c.password, region: c.region });
      c.password = ''; // the password is not kept in the page either
      if (res.status === 'verification_required') this.cloudResult = { verification: res.url || '' };
      else {
        this.cloudResult = { session: res.session, vacuums: res.vacuums || [], dreamehome: provider === 'dreamehome',
          reconnected: res.reconnected || [], orphans: res.orphans || [] };
      }
    } catch (e) {
      c.password = '';
      this.message = { kind: 'error', text: errorText(e, provider) };
    }
    this.cloudBusy = false;
    this.render();
  }

  async addCloud(v) {
    this.message = null;
    try {
      const added = await call('add_cloud', { session: this.cloudResult.session, did: v.did });
      this.message = { kind: 'ok', text: tr('dreame.add.success', { name: added.name }) };
      v.known = true;
    } catch (e) {
      this.message = { kind: 'error', text: errorText(e) };
    }
    this.render();
  }

  render() {
    this.shadowRoot.replaceChildren(el('style', { textContent: style }), ...messageNodes(this.message), this.localSection(), this.cloudSection());
  }
}

if (!customElements.get('dreame-add-page')) customElements.define('dreame-add-page', DreameAddPage);
