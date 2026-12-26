const API = 'https://captive-portal-ochre.vercel.app/api';
let PLANS = [];
let PLANS_BY_KEY = {};

let SECRET = sessionStorage.getItem('adminSecret') || '';

function fmtKES(n) { return 'Ksh ' + Number(n).toFixed(0); }
function fmtTime(ts) { return ts ? new Date(ts * 1000).toLocaleString('en-KE', { timeZone: 'Africa/Nairobi' }) : '—'; }
function fmtDur(s) {
    s = Number(s) || 0;
    if (s < 3600) return Math.floor(s / 60) + 'm';
    if (s < 86400) return (s / 3600).toFixed(1) + 'h';
    return (s / 86400).toFixed(1) + 'd';
}
function fmtMB(b) { return (Number(b) / 1e6).toFixed(0) + ' MB'; }

function toast(msg, ok = true) {
    const t = document.getElementById('toast');
    t.textContent = msg;
    t.className = 'fixed bottom-4 right-4 rounded px-4 py-2 text-sm border ' +
        (ok ? 'bg-emerald-900 border-emerald-600' : 'bg-red-900 border-red-600');
    setTimeout(() => t.className = 'hidden', 3000);
}

async function api(path, opts = {}) {
    opts.headers = Object.assign({ 'X-Admin-Secret': SECRET }, opts.headers || {});
    if (opts.body && typeof opts.body === 'object') {
        opts.headers['Content-Type'] = 'application/json';
        opts.body = JSON.stringify(opts.body);
    }
    const res = await fetch(API + path, opts);
    if (res.status === 403) { logout(); throw new Error('forbidden'); }
    const data = await res.json().catch(() => ({}));
    if (!res.ok) throw new Error(data.error || ('HTTP ' + res.status));
    return data;
}

function login() {
    SECRET = document.getElementById('admin-secret').value.trim();
    sessionStorage.setItem('adminSecret', SECRET);
    loadStats().then(showApp).catch(() => {
        document.getElementById('login-error').classList.remove('hidden');
        logout(false);
    });
}
function logout(clear = true) {
    if (clear) { SECRET = ''; sessionStorage.removeItem('adminSecret'); }
    document.getElementById('app').classList.add('hidden');
    document.getElementById('login-gate').classList.remove('hidden');
}
async function showApp() {
    document.getElementById('login-gate').classList.add('hidden');
    document.getElementById('app').classList.remove('hidden');

    try {
        const plans = await api('/admin/plans');
        PLANS = plans.map(p => p.Key);
        PLANS_BY_KEY = {};
        plans.forEach(p => { PLANS_BY_KEY[p.Key] = p; });
    } catch (e) {
        toast('Could not load plans: ' + e.message, false);
        PLANS = [];
        PLANS_BY_KEY = {};
    }
    fillPlanSelects();

    // Restore the last active tab from sessionStorage
    const savedTab = sessionStorage.getItem('adminActiveTab');
    if (savedTab && document.getElementById('tab-' + savedTab)) {
        const btn = document.querySelector(`.tab-btn[data-tab="${savedTab}"]`);
        if (btn) {
            switchTab(savedTab, btn);
        }
    }
}

function switchTab(tab, btn) {
    ['overview', 'payments', 'online', 'users', 'vouchers'].forEach(t =>
        document.getElementById('tab-' + t).classList.add('hidden'));
    document.getElementById('tab-' + tab).classList.remove('hidden');
    document.querySelectorAll('.tab-btn').forEach(b => b.classList.remove('active'));
    btn.classList.add('active');

    sessionStorage.setItem('adminActiveTab', tab);

    if (tab === 'payments') loadPayments();
    if (tab === 'online') loadSessions();
    if (tab === 'vouchers') loadVouchers();
}

function fillPlanSelects() {
    const groups = {};
    PLANS_BY_KEY && Object.values(PLANS_BY_KEY).forEach(p => {
        if (!groups[p.Category]) groups[p.Category] = [];
        groups[p.Category].push(p);
    });

    const order = ['Unlimited', 'Unlimited+', 'Data', 'Data+'];
    const opts = order.map(cat => {
        if (!groups[cat]) return '';
        const inner = groups[cat].map(p =>
            `<option value="${p.Key}">${p.Label}</option>`
        ).join('');
        return `<optgroup label="${cat}">${inner}</optgroup>`;
    }).join('');

    document.getElementById('v-plan').innerHTML = opts;
}

// ---- Overview ----
async function loadStats() {
    const s = await api('/admin/stats');
    document.getElementById('st-revenue').textContent = fmtKES(s.revenue_today);
    document.getElementById('st-payments').textContent = s.payments_today;
    document.getElementById('st-online').textContent = s.online_now;
    document.getElementById('st-capacity').textContent =
        s.capacity_max ? s.capacity_used + ' / ' + s.capacity_max : s.capacity_used + ' / ∞';
    document.getElementById('st-packages').textContent = s.active_packages;
    document.getElementById('st-vouchers').textContent = s.vouchers_unused + ' / ' + s.vouchers_used;

    const bp = document.getElementById('by-plan');
    if (!s.today_by_plan || !s.today_by_plan.length) {
        bp.innerHTML = '<p class="text-slate-500">No sales yet today.</p>';
    } else {
        bp.innerHTML = s.today_by_plan.map(r =>
            `<div class="flex justify-between"><span>${r.plan}</span>
             <span class="font-mono text-slate-300">${r.count} × ${fmtKES(r.amount)}</span></div>`).join('');
    }
}

// ---- Payments ----
async function loadPayments() {
    const days = document.getElementById('pay-days').value;
    const rows = await api('/admin/payments?days=' + days);
    document.getElementById('pay-rows').innerHTML = rows.map(p => `
        <tr class="border-b border-slate-800">
            <td class="py-1.5">${fmtTime(p.time)}</td>
            <td class="font-mono">${p.phone || '—'}</td>
            <td>${p.plan}</td>
            <td class="font-mono">${fmtKES(p.amount)}</td>
            <td>${p.method}</td>
            <td class="${p.status === 'refunded' ? 'text-red-400' : 'text-emerald-400'}">${p.status}</td>
            <td>${p.status === 'completed' ? `<button onclick="refund(${p.id})" class="text-red-400 underline">refund</button>` : ''}</td>
        </tr>`).join('') || '<tr><td colspan="7" class="py-3 text-slate-500">No payments in this range.</td></tr>';
}

async function refund(id) {
    if (!confirm('Mark payment #' + id + ' as refunded? (Do the actual M-Pesa reversal on your Till.)')) return;
    try { await api('/admin/refund', { method: 'POST', body: { id } }); toast('Marked refunded'); loadPayments(); }
    catch (e) { toast(e.message, false); }
}

// ---- Online ----
async function loadSessions() {
    const rows = await api('/admin/sessions');
    document.getElementById('sess-rows').innerHTML = rows.map(s => `
        <tr class="border-b border-slate-800">
            <td class="py-1.5 font-mono">${s.mac}</td>
            <td class="font-mono">${s.ip}</td>
            <td>${fmtTime(s.since)}</td>
            <td>${fmtDur(s.seconds)}</td>
            <td class="font-mono">${fmtMB(s.in_bytes)} / ${fmtMB(s.out_bytes)}</td>
            <td><button onclick="kick('${s.mac}')" class="text-red-400 underline">kick</button></td>
        </tr>`).join('') || '<tr><td colspan="6" class="py-3 text-slate-500">Nobody is online.</td></tr>';
}

// ---- Users ----
async function searchUsers() {
    const q = document.getElementById('user-q').value.trim();
    if (!q) return;
    const users = await api('/admin/users?q=' + encodeURIComponent(q));
    const box = document.getElementById('user-results');
    if (!users.length) { box.innerHTML = '<p class="text-slate-500 text-sm">No user found for "' + q + '".</p>'; return; }

    box.innerHTML = users.map((u, i) => `
        <div class="bg-slate-900 border border-slate-700 rounded-lg p-3 text-sm">
            <div class="flex flex-wrap gap-x-4 gap-y-1 mb-2">
                <span class="font-mono font-bold">${u.mac}</span>
                <span class="text-slate-400">📞 ${u.phone || '—'}</span>
                <span class="${u.seconds_remaining > 0 ? 'text-emerald-400' : 'text-slate-500'}">⏱ ${fmtDur(u.seconds_remaining)} left</span>
                <span class="${u.bytes_remaining > 0 ? 'text-emerald-400' : 'text-slate-500'}">📦 ${u.bytes_remaining >= 0 ? fmtMB(u.bytes_remaining) : 'no data plan'}</span>
                ${u.uptime_limit ? `<span class="text-blue-400">active-time ${u.uptime_limit}</span>` : ''}
            </div>
            <div class="flex flex-wrap gap-2 items-center mb-2">
                <select id="grant-plan-${i}" class="bg-slate-800 border border-slate-700 rounded px-2 py-1 text-xs">
                    ${PLANS.map(p => `<option value="${p}">${PLANS_BY_KEY[p] ? PLANS_BY_KEY[p].Label : p}</option>`).join('')}
                </select>
                <button onclick="grant('${u.mac}', ${i})" class="text-xs bg-emerald-600 px-2 py-1 rounded">Grant plan</button>
                <input id="add-min-${i}" type="number" value="30" min="1" class="w-16 bg-slate-800 border border-slate-700 rounded px-2 py-1 text-xs">
                <button onclick="addTime('${u.mac}', ${i})" class="text-xs bg-blue-600 px-2 py-1 rounded">+ minutes</button>
                <button onclick="kick('${u.mac}')" class="text-xs bg-red-700 px-2 py-1 rounded">Kick</button>
                <button onclick="warnUser('${u.phone}')" class="text-xs bg-slate-700 px-2 py-1 rounded">Warn (SMS)</button>
            </div>
            <details class="text-xs text-slate-400">
                <summary class="cursor-pointer">History (${u.sessions.length} sessions, ${u.payments.length} payments)</summary>
                <div class="mt-1 space-y-0.5">
                    ${u.payments.map(p => `<div>💰 ${fmtTime(p.time)} — ${p.plan} — ${fmtKES(p.amount)} (${p.method}, ${p.status})</div>`).join('')}
                    ${u.sessions.map(s => `<div>🔌 ${fmtTime(s.start)} — ${fmtDur(s.seconds)}${s.cause ? ' (' + s.cause + ')' : ''}</div>`).join('')}
                </div>
            </details>
        </div>`).join('');
}

async function grant(mac, i) {
    const plan = document.getElementById('grant-plan-' + i).value;
    if (!confirm(`Grant "${plan}" to ${mac}? This REPLACES their current package.`)) return;
    try { await api('/admin/grant', { method: 'POST', body: { mac, plan } }); toast('Granted ' + plan); }
    catch (e) { toast(e.message, false); }
}
async function addTime(mac, i) {
    const minutes = parseInt(document.getElementById('add-min-' + i).value, 10);
    try { await api('/admin/addtime', { method: 'POST', body: { mac, minutes } }); toast('Added ' + minutes + ' min'); }
    catch (e) { toast(e.message, false); }
}
async function kick(mac) {
    if (!confirm('Kick ' + mac + '? They lose access immediately.')) return;
    try { await api('/admin/kick', { method: 'POST', body: { mac } }); toast('Kicked ' + mac); loadSessions(); }
    catch (e) { toast(e.message, false); }
}
async function warnUser(phone) {
    if (!phone) { toast('No phone on file for this user.', false); return; }
    const msg = prompt('SMS to ' + phone + ':', 'OpenNet WiFi: Your package is about to expire. Renew now to stay online. Support: 0703250472');
    if (!msg) return;
    try { await api('/admin/sms', { method: 'POST', body: { phone, message: msg } }); toast('SMS sent'); }
    catch (e) { toast(e.message, false); }
}

// ---- Vouchers ----
async function genVouchers() {
    const body = {
        plan: document.getElementById('v-plan').value,
        count: parseInt(document.getElementById('v-count').value, 10),
        amount: parseFloat(document.getElementById('v-amount').value) || 0,
        prefix: document.getElementById('v-prefix').value.trim(),
        max_uses: parseInt(document.getElementById('v-maxuses').value, 10) || 1,
        valid_days: parseInt(document.getElementById('v-days').value, 10) || 0
    };
    try {
        const res = await api('/admin/vouchers', { method: 'POST', body });
        document.getElementById('v-out').textContent = res.codes.join('\n');
        toast('Generated ' + res.codes.length + ' codes');
        loadVouchers();
    } catch (e) { toast(e.message, false); }
}

async function loadVouchers() {
    const f = document.getElementById('v-filter').value;
    const rows = await api('/admin/vouchers/list?status=' + f);
    document.getElementById('v-rows').innerHTML = rows.map(v => {
        const expires = v.valid_until && v.valid_until > 0
            ? new Date(v.valid_until * 1000).toLocaleDateString('en-CA') // YYYY-MM-DD
            : '—';
        return `
        <tr class="border-b border-slate-800">
            <td class="py-1.5 font-mono">${v.code}</td>
            <td>${v.plan}</td>
            <td class="font-mono">${v.used_count}/${v.max_uses}</td>
            <td class="${v.status === 'unused' ? 'text-emerald-400' : v.status === 'revoked' ? 'text-red-400' : 'text-slate-400'}">${v.status}</td>
            <td class="font-mono text-slate-400">${expires}</td>
            <td class="text-right">
                <div class="flex justify-end gap-1">
                    <button onclick="copyVoucher('${v.code}')" title="Copy code"
                        class="p-1 rounded hover:bg-slate-700 text-slate-400 hover:text-emerald-400">
                        <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M8 16H6a2 2 0 01-2-2V6a2 2 0 012-2h8a2 2 0 012 2v2m-6 12h8a2 2 0 002-2v-8a2 2 0 00-2-2h-8a2 2 0 00-2 2v8a2 2 0 002 2z"></path></svg>
                    </button>
                    <button onclick="showVoucherQR('${v.code}')" title="Show QR code"
                        class="p-1 rounded hover:bg-slate-700 text-slate-400 hover:text-blue-400">
                        <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M12 4v1m6 11h2m-6 0h-2v4m0-11v3m0 0h.01M12 12h4.01M16 20h4M4 12h4m12 0h.01M5 8h2a1 1 0 001-1V5a1 1 0 00-1-1H5a1 1 0 00-1 1v2a1 1 0 001 1zm12 0h2a1 1 0 001-1V5a1 1 0 00-1-1h-2a1 1 0 00-1 1v2a1 1 0 001 1zM5 20h2a1 1 0 001-1v-2a1 1 0 00-1-1H5a1 1 0 00-1 1v2a1 1 0 001 1z"></path></svg>
                    </button>
                    ${v.status === 'unused' ? `
                    <button onclick="revokeV('${v.code}')" title="Revoke voucher"
                        class="p-1 rounded hover:bg-slate-700 text-slate-400 hover:text-red-400">
                        <svg class="w-4 h-4" fill="none" stroke="currentColor" viewBox="0 0 24 24"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M19 7l-.867 12.142A2 2 0 0116.138 21H7.862a2 2 0 01-1.995-1.858L5 7m5 4v6m4-6v6m1-10V4a1 1 0 00-1-1h-4a1 1 0 00-1 1v3M4 7h16"></path></svg>
                    </button>` : ''}
                </div>
            </td>
        </tr>`;
    }).join('') || '<tr><td colspan="6" class="py-3 text-slate-500">No vouchers.</td></tr>';
}

window.copyVoucher = function (code) {
    navigator.clipboard.writeText(code).then(() => {
        toast('Copied: ' + code);
    }).catch(() => {
        // Fallback for older browsers
        const input = document.createElement('input');
        input.value = code;
        document.body.appendChild(input);
        input.select();
        document.execCommand('copy');
        document.body.removeChild(input);
        toast('Copied: ' + code);
    });
};

window.showVoucherQR = function(code) {
    const dst = encodeURIComponent(`http://hotspot.wifi/?voucher=${encodeURIComponent(code)}&activate=true`);
    const url = `http://hotspot.wifi/login?dst=${dst}`;
    const qrUrl = `${API}/qr?voucher=${encodeURIComponent(code)}`;
    
    const modal = document.createElement('div');
    modal.className = 'fixed inset-0 bg-black/80 z-50 flex items-center justify-center';
    modal.onclick = (e) => { if (e.target === modal) modal.remove(); };
    modal.innerHTML = `
        <div class="bg-slate-800 p-6 rounded-xl border border-slate-700 text-center">
            <h3 class="text-lg font-bold mb-2 font-mono">${code}</h3>
            <img src="${qrUrl}" alt="QR Code" class="mx-auto rounded-lg" style="width:256px;height:256px;">
            <p class="text-xs text-slate-400 mt-2">Scan to redeem</p>
            <p class="text-xs text-slate-500 mt-1 font-mono break-all">${url}</p>
            <button onclick="this.closest('.fixed').remove()" 
                class="mt-4 bg-slate-700 px-4 py-1.5 rounded text-sm">Close</button>
        </div>`;
    document.body.appendChild(modal);
};

async function revokeV(code) {
    if (!confirm('Revoke ' + code + '?')) return;
    try { await api('/admin/vouchers/revoke', { method: 'POST', body: { code } }); toast('Revoked'); loadVouchers(); }
    catch (e) { toast(e.message, false); }
}

// ---- Boot ----
setInterval(() => {
    document.getElementById('clock').textContent =
        new Date().toLocaleString('en-KE', { timeZone: 'Africa/Nairobi' });
}, 1000);

if (SECRET) {
    loadStats().then(showApp).catch(() => logout());
} else {
    logout(false);
}