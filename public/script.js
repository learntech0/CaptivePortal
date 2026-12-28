(async function () {
    const BACKEND_REGISTER = 'https://captive-portal-ochre.vercel.app/api/register';
    const BACKEND_STATUS = 'https://captive-portal-ochre.vercel.app/api/status';
    const BACKEND_RECONNECT = 'https://captive-portal-ochre.vercel.app/api/reconnect';
    const BACKEND_VOUCHER = 'https://captive-portal-ochre.vercel.app/api/voucher';
    const BACKEND_DEVICES = 'https://captive-portal-ochre.vercel.app/api/devices';

    const hasValidMac = clientMac && !clientMac.includes('$(') && clientMac !== '00:00:00:00:00:00';
    const loginBase = (typeof loginLinkOnly === 'string' && loginLinkOnly.startsWith('http'))
        ? loginLinkOnly.split('?')[0]
        : 'http://hotspot.wifi/login';

    function buildLoginUrl() {
        const sep = loginBase.includes('?') ? '&' : '?';
        return `${loginBase}${sep}username=${encodeURIComponent(clientMac)}&password=${encodeURIComponent(clientMac)}`;
    }

    const LOGIN_GUARD_KEY = `loginAttempt:${clientMac}`;

    function canAutoLogin() {
        const last = Number(sessionStorage.getItem(LOGIN_GUARD_KEY) || 0);
        return Date.now() - last > 120000; // 2 min cooldown
    }

    function forceHotspotLogin(delayMs = 1500) {
        sessionStorage.setItem(LOGIN_GUARD_KEY, String(Date.now()));
        setTimeout(() => {
            window.location.href = buildLoginUrl();
        }, delayMs);
    }

    document.getElementById('dev-mac').textContent = `MAC: ${clientMac}`;

    const statusBox = document.getElementById('status');
    let pendingPayment = { amount: 0, desc: '', btn: null };

    function showStatus(msg, type = 'error', showConnectBtn = false) {
        statusBox.innerHTML = '';
        const text = document.createElement('span');
        text.textContent = msg;
        statusBox.appendChild(text);

        if (showConnectBtn && hasValidMac) {
            const btn = document.createElement('button');
            btn.type = 'button';
            btn.textContent = 'Connect now';
            btn.className = 'ml-3 underline font-bold text-white';
            btn.onclick = () => forceHotspotLogin(0);
            statusBox.appendChild(btn);
        }

        statusBox.className = 'w-full max-w-md mt-4 rounded-lg px-4 py-3 text-sm ' + (type === 'error'
            ? 'bg-red-500/15 border border-red-500/40 text-red-300'
            : 'bg-emerald-500/15 border border-emerald-500/40 text-emerald-300');
        statusBox.classList.remove('hidden');
    }

    function clearStatus() { statusBox.classList.add('hidden'); }

    if (hasValidMac) {
        try {
            const res = await fetch(`${BACKEND_STATUS}?mac=${encodeURIComponent(clientMac)}`);
            const data = await res.json();
            if (data.status === 'active') {
                showStatus(`✅ You have an active package${data.minutes_left ? ' — ' + data.minutes_left + ' min left' : ''}. If you are not browsing, tap Connect now.`, 'success', true);
            } else if (data.status === 'paid_offline' && data.can_login) {
                const modalOpen = Boolean(document.querySelector('.modal.active'));
                if (!modalOpen && canAutoLogin()) {
                    showStatus('💡 Package ready — connecting you now...', 'success', true);
                    forceHotspotLogin(1200);
                } else {
                    showStatus('💡 Package found for this MAC, but auto-login did not complete.', 'success', true);
                }
            }
        } catch (e) { /* ignore */ }
    }

    // --- QR Voucher Auto-Fill / Auto-Activate ---
    const urlParams = new URLSearchParams(window.location.search);
    const qrVoucher = urlParams.get('voucher');
    const qrActivate = urlParams.get('activate') === 'true';
    const qrPhone = urlParams.get('phone') || '';

    if (qrVoucher) {
        const voucherInput = document.getElementById('voucher-code');
        if (voucherInput) voucherInput.value = qrVoucher.toUpperCase();

        // Pre-fill phone if provided in URL (e.g. from admin-targeted SMS/QR)
        if (qrPhone) {
            const phoneInput = document.getElementById('voucher-phone');
            if (phoneInput) phoneInput.value = qrPhone;
        }

        if (qrActivate && hasValidMac) {
            showStatus('Activating voucher...', 'success');
            setTimeout(() => window.redeemVoucher(), 500);
        } else {
            document.getElementById('voucher-modal').classList.add('active');
        }
    }

    window.switchTab = function (tabId, btn) {
        document.querySelectorAll('[id^="tab-"]').forEach(el => el.classList.add('hidden'));
        document.getElementById('tab-' + tabId).classList.remove('hidden');

        document.querySelectorAll('.tab-btn').forEach(el => el.classList.remove('active'));
        btn.classList.add('active');

        localStorage.setItem('activeTab', tabId);
    };

    (function restoreTab() {
        const savedTab = localStorage.getItem('activeTab');
        if (!savedTab) return;
        const btn = document.querySelector(`.tab-btn[data-tab="${savedTab}"]`);
        const panel = document.getElementById('tab-' + savedTab);
        if (btn && panel) {
            document.querySelectorAll('[id^="tab-"]').forEach(el => el.classList.add('hidden'));
            panel.classList.remove('hidden');
            document.querySelectorAll('.tab-btn').forEach(el => el.classList.remove('active'));
            btn.classList.add('active');
        }
    })();

    window.promptPay = function (amount, desc, btn) {
        if (!hasValidMac) {
            showStatus('Device MAC not detected. Reopen the captive portal from Wi-Fi sign-in.', 'error');
            return;
        }
        const phone = localStorage.getItem('userPhone');
        if (phone) {
            executePayment(phone, amount, desc, btn);
        } else {
            pendingPayment = { amount, desc, btn };
            document.getElementById('modal-package-name').textContent = desc;
            document.getElementById('modal-package-price').textContent = amount;
            document.getElementById('modal-phone').value = '';
            document.getElementById('modal-remember-phone').checked = false;
            document.getElementById('phone-modal').classList.add('active');
            document.getElementById('modal-phone').focus();
        }
    };

    window.submitPhoneAndPay = function () {
        const phone = document.getElementById('modal-phone').value.trim();
        const remember = document.getElementById('modal-remember-phone').checked;
        if (!phone) { alert("Please enter a phone number."); return; }

        if (remember) {
            localStorage.setItem('userPhone', phone);
        } else {
            localStorage.removeItem('userPhone');
        }

        document.getElementById('phone-modal').classList.remove('active');
        executePayment(phone, pendingPayment.amount, pendingPayment.desc, pendingPayment.btn);
    };

    function normalizePhone(raw) {
        const digits = raw.replace(/[^\d]/g, '');
        if (/^0[17]\d{8}$/.test(digits)) return '254' + digits.slice(1);
        if (/^254[17]\d{8}$/.test(digits)) return digits;
        if (/^[17]\d{8}$/.test(digits)) return '254' + digits;
        return null;
    }

    async function executePayment(rawPhone, amount, desc, btn) {
        clearStatus();
        const normalized = normalizePhone(rawPhone);
        if (!normalized) { showStatus('Invalid phone number format.', 'error'); return; }

        document.querySelectorAll('button[onclick^="promptPay"]').forEach(b => b.disabled = true);
        const originalLabel = btn.textContent;
        btn.textContent = 'Sending...';

        try {
            const res = await fetch(BACKEND_REGISTER, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ phone: normalized, amount, mac: clientMac, router_ip: routerIp, description: desc })
            });
            const data = await res.json();

            if (!res.ok || data.error) {
                showStatus(data.error || 'Request failed.', 'error');
                unlockButtons(btn, originalLabel);
            } else {
                showStatus('STK Push sent! Enter your PIN.', 'success');
                btn.textContent = 'Waiting for PIN...';
                setTimeout(() => {
                    pollStatus(btn, originalLabel);
                }, 6000);
            }
        } catch (e) {
            showStatus('Connection error.', 'error');
            unlockButtons(btn, originalLabel);
        }
    }

    function unlockButtons(btn, originalLabel) {
        document.querySelectorAll('button[onclick^="promptPay"]').forEach(b => b.disabled = false);
        btn.textContent = originalLabel;
    }

    function pollStatus(btn, originalLabel) {
        let attempts = 0;
        const maxAttempts = 20; // ~60s at 3s intervals

        const interval = setInterval(async () => {
            attempts++;
            try {
                const res = await fetch(`${BACKEND_STATUS}?mac=${encodeURIComponent(clientMac)}`);
                const data = await res.json();
                const isReady = data.status === 'active' || (data.status === 'paid_offline' && data.can_login);
                if (isReady) {
                    clearInterval(interval);
                    showStatus('🎉 Payment Confirmed! Logging you in...', 'success', true);
                    btn.textContent = 'Connected';
                    forceHotspotLogin(1500);
                    return;
                }
            } catch (e) { /* ignore */ }

            if (attempts >= maxAttempts) {
                clearInterval(interval);
                showStatus('Still waiting for M-Pesa confirmation. If you already paid, tap Connect now.', 'error', true);
                unlockButtons(btn, originalLabel);
            }
        }, 3000);
    }

    function normalizeMac(raw) {
        const clean = raw.replace(/[^0-9A-Fa-f]/g, '').toUpperCase();
        if (clean.length !== 12) return null;
        return clean.match(/.{2}/g).join(':');
    }

    window.payForTV = async function () {
        const rawMac = document.getElementById('tv-mac').value.trim();
        const mac = normalizeMac(rawMac);
        const packageValue = document.getElementById('tv-package').value;
        const phone = normalizePhone(document.getElementById('tv-phone').value.trim());
        const remember = document.getElementById('tv-remember-phone').checked;

        if (!mac || !packageValue || !phone) {
            alert("Please check the MAC address, package, and phone number.");
            return;
        }

        if (remember) {
            localStorage.setItem('userPhone', document.getElementById('tv-phone').value.trim());
        }

        const [amountStr, description] = packageValue.split('|');
        const amount = parseFloat(amountStr);

        try {
            const res = await fetch(BACKEND_REGISTER, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({
                    phone: phone,
                    amount: amount,
                    mac: mac,
                    router_ip: routerIp,
                    description: description
                })
            });
            const data = await res.json();
            if (res.ok) {
                alert("STK Push sent to your phone! Once paid, the TV will connect.");
                document.getElementById('tv-modal').classList.remove('active');
            } else {
                alert(data.error || "Failed to initiate payment.");
            }
        } catch (e) {
            alert("Connection error.");
        }
    };

    window.reconnectUser = async function () {
        const raw = document.getElementById('reconnect-phone').value.trim();

        // 000 is the sentinel for "voucher user with no phone on file"
        const isSentinel = raw === '000';

        let phone;
        if (isSentinel) {
            phone = '000';
        } else {
            phone = normalizePhone(raw);
            if (!phone) { alert("Enter a valid phone number, or 000 if you used a voucher without a phone."); return; }
        }

        try {
            const res = await fetch(BACKEND_RECONNECT, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ phone: phone, mac: clientMac })
            });
            const data = await res.json();
            if (res.ok) {
                if (!isSentinel) localStorage.setItem('userPhone', phone);
                showStatus('Reconnected! Logging you in...', 'success', true);
                forceHotspotLogin(800);
            } else {
                alert(data.message || "No active package found for this device.");
            }
        } catch (e) {
            alert("Connection error.");
        }
    };

    window.fetchDevices = async function () {
        const list = document.getElementById('device-list');
        try {
            const res = await fetch(`${BACKEND_DEVICES}?router=${encodeURIComponent(routerIp)}`);
            const devices = await res.json();
            list.innerHTML = '';

            const candidates = (devices || []).filter(d => !d.authorized && d.mac !== clientMac);
            if (!candidates.length) {
                list.innerHTML = '<p class="text-slate-500 px-2">No unpaid devices found. Enter the MAC manually above.</p>';
                return;
            }
            candidates.forEach(d => {
                const row = document.createElement('button');
                row.type = 'button';
                row.className = 'w-full text-left px-2 py-1 rounded hover:bg-slate-800 flex justify-between items-center';
                row.innerHTML = '<span class="font-mono">' + d.mac + '</span><span class="text-slate-500">' + (d.uptime || '') + '</span>';
                row.onclick = () => { document.getElementById('tv-mac').value = d.mac; };
                list.appendChild(row);
            });
            document.getElementById('tv-device-section').classList.remove('hidden');
        } catch (e) {
            list.innerHTML = '<p class="text-slate-500 px-2">Could not load devices. Enter the MAC manually.</p>';
        }
    };

    window.redeemVoucher = async function () {
        const code = document.getElementById('voucher-code').value.trim().toUpperCase();
        if (!code) { alert('Enter your voucher code.'); return; }

        // Phone is optional on voucher redemption. Empty string = not provided.
        const rawPhone = document.getElementById('voucher-phone').value.trim();
        let phone = '';
        if (rawPhone) {
            const norm = normalizePhone(rawPhone);
            if (!norm) {
                alert('Phone number looks invalid. Leave it blank if you do not want to add one.');
                return;
            }
            phone = norm;
        }

        try {
            const res = await fetch(BACKEND_VOUCHER, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ code: code, mac: clientMac, phone: phone })
            });
            const data = await res.json();
            if (res.ok) {
                showStatus('Voucher accepted! Logging you in...', 'success', true);
                document.getElementById('voucher-modal').classList.remove('active');
                forceHotspotLogin(1200);
            } else {
                alert(data.message || 'Invalid or already-used voucher code.');
            }
        } catch (e) {
            alert('Connection error.');
        }
    };
})();