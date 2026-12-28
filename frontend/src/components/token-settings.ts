/**
 * Settings → API tokens. Through the HA sidebar no token is needed; anything
 * that calls the add-on directly on port 8099 must send one.
 */

import { api, type ApiToken } from '../services/api';

const SCOPES: [string, string, string][] = [
  ['read', 'Read', 'Status, bookings, slot map; PIN codes are hidden'],
  ['lock', 'Lock control', 'Read, plus lock, unlock and refresh locks'],
  ['full', 'Full', 'Everything: codes, PIN changes, settings (not token management)'],
];

function esc(s: unknown): string {
  return String(s ?? '').replace(/[&<>"']/g, (c) => (
    { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c] as string));
}

function when(s?: string): string {
  return s ? new Date(s).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' }) : '';
}

export function TokenSettingsCard(): string {
  return `<div class="col-12">
    <div class="card">
      <div class="card-header">API tokens</div>
      <div class="card-body" id="tokenSettings">
        <div class="text-muted small">Loading…</div>
      </div>
    </div>
  </div>`;
}

let created: { token: string; name: string } | null = null;

export async function initTokenSettings(): Promise<void> {
  const root = document.getElementById('tokenSettings');
  if (!root) return;
  const who = await api.whoami().catch(() => ({ ingress: false } as { ingress: boolean; scope?: string; token_name?: string }));
  if (!who.ingress) {
    root.innerHTML = `<p class="mb-0 small">You're signed in with the API token <strong>${esc(who.token_name ?? '')}</strong>
      (${esc(who.scope ?? '')}). Tokens can only be created or revoked from the Home Assistant sidebar.</p>`;
    return;
  }
  let tokens: ApiToken[] = [];
  try {
    tokens = await api.listTokens();
  } catch (e) {
    root.innerHTML = `<div class="alert alert-danger small">Couldn't load tokens: ${esc((e as Error).message)}</div>`;
    return;
  }
  root.innerHTML = `
    <p class="form-text mt-0">Opened from the Home Assistant sidebar, this app needs no token. Anything that calls it
      directly on port 8099 (scripts, Home Assistant REST commands, a LAN bookmark) must send a token as
      <code>Authorization: Bearer &lt;token&gt;</code>.</p>
    ${created ? `<div class="alert alert-success">
      <div class="mb-1">Token <strong>${esc(created.name)}</strong> created. Copy it now; it won't be shown again.</div>
      <div class="input-group input-group-sm">
        <input class="form-control font-monospace" id="newTokenValue" readonly value="${esc(created.token)}">
        <button class="btn btn-outline-secondary" type="button" data-tok-act="copy">Copy</button>
      </div></div>` : ''}
    ${tokens.length ? `<div class="table-responsive"><table class="table table-sm align-middle">
      <thead><tr><th>Name</th><th>Access</th><th>Created</th><th>Expires</th><th>Last used</th><th></th></tr></thead>
      <tbody>${tokens.map((t) => `<tr class="${t.expired ? 'text-muted' : ''}">
        <td>${esc(t.name)} <span class="text-muted small font-monospace">${esc(t.prefix)}…</span></td>
        <td>${esc(SCOPES.find((s) => s[0] === t.scope)?.[1] ?? t.scope)}</td>
        <td class="small">${esc(when(t.created_at))}</td>
        <td class="small">${t.expires_at ? (t.expired ? '<span class="badge bg-secondary">Expired</span>' : esc(when(t.expires_at))) : 'Never'}</td>
        <td class="small">${t.last_used_at ? `${esc(when(t.last_used_at))}<br><span class="text-muted">${esc(t.last_used_ip ?? '')}</span>` : 'Never'}</td>
        <td class="text-end"><button class="btn btn-sm btn-outline-danger" type="button" data-tok-act="revoke" data-id="${esc(t.id)}" data-name="${esc(t.name)}">Revoke</button></td>
      </tr>`).join('')}</tbody></table></div>` : '<p class="small text-muted">No tokens yet.</p>'}
    <form class="row g-2 align-items-end" id="newTokenForm">
      <div class="col-md-4"><label class="form-label small" for="tokName">Name</label>
        <input class="form-control form-control-sm" id="tokName" placeholder="For example: Home Assistant dashboard" required maxlength="60"></div>
      <div class="col-md-3"><label class="form-label small" for="tokScope">Access</label>
        <select class="form-select form-select-sm" id="tokScope">
          ${SCOPES.map(([v, l, h]) => `<option value="${v}" title="${esc(h)}">${l}</option>`).join('')}
        </select></div>
      <div class="col-md-3"><label class="form-label small" for="tokExpiry">Expires</label>
        <select class="form-select form-select-sm" id="tokExpiry">
          <option value="0">Never</option><option value="30">In 30 days</option>
          <option value="90" selected>In 90 days</option><option value="365">In 1 year</option>
        </select></div>
      <div class="col-md-2"><button class="btn btn-sm btn-primary w-100" type="submit">Create token</button></div>
      <div class="col-12 form-text" id="tokScopeHelp">${esc(SCOPES[0][2])}</div>
    </form>`;

  root.querySelector('#tokScope')?.addEventListener('change', (e) => {
    const v = (e.target as HTMLSelectElement).value;
    const help = document.getElementById('tokScopeHelp');
    if (help) help.textContent = SCOPES.find((s) => s[0] === v)?.[2] ?? '';
  });
  root.querySelector('#newTokenForm')?.addEventListener('submit', async (e) => {
    e.preventDefault();
    const name = (document.getElementById('tokName') as HTMLInputElement).value;
    const scope = (document.getElementById('tokScope') as HTMLSelectElement).value;
    const days = parseInt((document.getElementById('tokExpiry') as HTMLSelectElement).value, 10);
    try {
      const r = await api.createToken(name, scope, days);
      created = { token: r.token, name: r.info.name };
      await initTokenSettings();
    } catch (err) {
      alert('Error: ' + (err as Error).message);
    }
  });
  root.querySelectorAll<HTMLButtonElement>('[data-tok-act]').forEach((b) => b.addEventListener('click', async () => {
    if (b.dataset.tokAct === 'copy') {
      const input = document.getElementById('newTokenValue') as HTMLInputElement;
      input.select();
      try { await navigator.clipboard.writeText(input.value); b.textContent = 'Copied'; } catch { document.execCommand('copy'); b.textContent = 'Copied'; }
      return;
    }
    if (!confirm(`Revoke the token "${b.dataset.name}"? Anything using it stops working immediately.`)) return;
    try {
      await api.revokeToken(b.dataset.id!);
      created = null;
      await initTokenSettings();
    } catch (err) {
      alert('Error: ' + (err as Error).message);
    }
  }));
}
