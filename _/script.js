(async function () {
    const BACKEND_REGISTER = 'https://captive-portal-ochre.vercel.app/api/register';
    const BACKEND_STATUS = 'https://captive-portal-ochre.vercel.app/api/status';
    const BACKEND_RECONNECT = 'https://captive-portal-ochre.vercel.app/api/reconnect';
    const BACKEND_VOUCHER = 'https://captive-portal-ochre.vercel.app/api/voucher';
    const BACKEND_DEVICES = 'https://captive-portal-ochre.vercel.app/api/devices';

    document.getElementById('dev-mac').textContent = `MAC: ${clientMac}`;

    const statusBox = document.getElementById('status');
    let pendingPayment = { amount: 0, desc: '', btn: null };

    function showStatus(msg, type = 'error') {
        statusBox.textContent = msg;
        statusBox.className = 'w-full max-w-md mt-4 rounded-lg px-4 py-3 text-sm ' + (type === 'error' ? 'bg-red-500/15 border border-red-500/40 text-red-300' : 'bg-emerald-500/15 border border-emerald-500/40 text-emerald-300');
        statusBox.classList.remove('hidden');
    }

    function clearStatus() { statusBox.classList.add('hidden'); }

    // On page load, check current status
    try {
        const res = await fetch(`${BACKEND_STATUS}?mac=${clientMac}`);
        const data = await res.json();
        if (data.status === 'active') {
            showStatus(`✅ You are online${data.minutes_left ? ' — ' + data.minutes_left + ' min left' : ''}.`, 'success');
            document.querySelectorAll('button[onclick^="promptPay"]').forEach(b => b.disabled = true);
        } else if (data.status === 'paid_offline') {
            showStatus(`💡 You have a package with credit remaining. Click "Reconnect" to get back online.`, 'success');
        }
    } catch (e) { /* ignore */ }

    // Tab Switching Logic
    window.switchTab = function (tabId, btn) {
        document.querySelectorAll('[id^="tab-"]').forEach(el => el.classList.add('hidden'));
        document.getElementById('tab-' + tabId).classList.remove('hidden');

        document.querySelectorAll('.tab-btn').forEach(el => el.classList.remove('active'));
        btn.classList.add('active');

        localStorage.setItem('activeTab', tabId);
    };

    // Restore last selected tab on page load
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

    // Initiate Payment (Check if phone exists)
    window.promptPay = function (amount, desc, btn) {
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

        // Lock buttons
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
                // Give the user time to see the PIN prompt and enter it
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

        const interval = setInterval(async () => {
            attempts++;
            try {
                const res = await fetch(`${BACKEND_STATUS}?mac=${clientMac}`);
                const data = await res.json();
                if (data.status === 'active') {
                    clearInterval(interval);
                    showStatus(`🎉 Payment Successful! You are online.`, 'success');
                    btn.textContent = 'Connected';

                    // Wait 2s for MikroTik to see the new radreply row, then force login
                    setTimeout(() => {
                        window.location.href = `http://hotspot.wifi/login?username=${clientMac}&password=${clientMac}`;
                    }, 2000);
                    return;
                }
            } catch (e) { }

            if (attempts >= 10) {
                clearInterval(interval);
                showStatus('Payment timed out. Please check your M-Pesa messages.', 'error');
                unlockButtons(btn, originalLabel);
            }
        }, 3000);
    }

    // Helper: normalize MAC to AA:BB:CC:DD:EE:FF
    function normalizeMac(raw) {
        const clean = raw.replace(/[^0-9A-Fa-f]/g, '').toUpperCase();
        if (clean.length !== 12) return null;
        return clean.match(/.{2}/g).join(':');
    }

    // Pay for TV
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

    // Reconnect Logic
    window.reconnectUser = async function () {
        const phone = normalizePhone(document.getElementById('reconnect-phone').value.trim());
        if (!phone) { alert("Enter a valid phone number."); return; }

        try {
            const res = await fetch(BACKEND_RECONNECT, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ phone, mac: clientMac })
            });
            const data = await res.json();
            if (res.ok) {
                localStorage.setItem('userPhone', phone);
                alert("Reconnected! You are now online.");
                window.location.href = `http://hotspot.wifi/login?username=${clientMac}&password=${clientMac}`;
            } else {
                alert(data.message || "No active package found for this device.");
            }
        } catch (e) {
            alert("Connection error.");
        }
    };

    // Fetch unauthenticated hotspot devices from the MikroTik (for the TV modal)
    window.fetchDevices = async function () {
        const list = document.getElementById('device-list');
        try {
            const res = await fetch(`${BACKEND_DEVICES}?router=${routerIp}`);
            const devices = await res.json();
            list.innerHTML = '';

            const candidates = (devices || []).filter(d => !d.authorized && d.mac !== clientMac);
            if (!candidates.length) {
                list.innerHTML = '<p class="text-slate-500 px-2">No unpaid devices found. Enter the MAC manually below.</p>';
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

    // Redeem a printed voucher code
    window.redeemVoucher = async function () {
        const code = document.getElementById('voucher-code').value.trim().toUpperCase();
        if (!code) { alert('Enter your voucher code.'); return; }

        try {
            const res = await fetch(BACKEND_VOUCHER, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ code: code, mac: clientMac })
            });
            const data = await res.json();
            if (res.ok) {
                alert('Voucher accepted: ' + (data.plan || 'package') + ' activated!');
                document.getElementById('voucher-modal').classList.remove('active');
                setTimeout(() => {
                    window.location.href = `http://hotspot.wifi/login?username=${clientMac}&password=${clientMac}`;
                }, 1500);
            } else {
                alert(data.message || 'Invalid or already-used voucher code.');
            }
        } catch (e) {
            alert('Connection error.');
        }
    };
})();