(async function () {
    const BACKEND_REGISTER = 'https://captive-portal-ochre.vercel.app/api/register';
    const BACKEND_STATUS = 'https://captive-portal-ochre.vercel.app/api/status';
    const BACKEND_RECONNECT = 'https://captive-portal-ochre.vercel.app/api/reconnect';
    const BACKEND_DEVICES = 'https://captive-portal-ochre.vercel.app/api/devices';
    const routerIp = '192.168.88.1'; 

    document.getElementById('dev-mac').textContent = `MAC: ${clientMac}`;

    const phoneInput = document.getElementById('phone');
    const phoneError = document.getElementById('phone-error');
    const statusBox = document.getElementById('status');
    const buyButtons = document.querySelectorAll('button[onclick^="pay"]');

    function showStatus(msg, type = 'error') {
        statusBox.textContent = msg;
        statusBox.className = 'w-full max-w-md mt-4 rounded-lg px-4 py-3 text-sm ' + (type === 'error' ? 'bg-red-500/15 border border-red-500/40 text-red-300' : 'bg-emerald-500/15 border border-emerald-500/40 text-emerald-300');
        statusBox.classList.remove('hidden');
    }
    
    function clearStatus() { statusBox.classList.add('hidden'); }

    function lockUI(msg) {
        buyButtons.forEach(b => { b.disabled = true; if(msg) b.textContent = msg; });
        phoneInput.disabled = true;
    }

    function unlockUI() {
        buyButtons.forEach(b => { b.disabled = false; b.textContent = 'Buy'; });
        phoneInput.disabled = false;
    }

    // Check status on load
    try {
        const res = await fetch(`${BACKEND_STATUS}?mac=${clientMac}`);
        const data = await res.json();
        if (data.status === 'active' && data.minutes_left > 0) {
            showStatus(`✅ You are already connected. Time remaining: ${data.minutes_left} minutes.`, 'success');
            lockUI('Connected');
        }
    } catch (e) { console.log("Status check failed"); }

    function normalizePhone(raw) {
        const digits = raw.replace(/[^\d]/g, '');
        if (/^0[17]\d{8}$/.test(digits)) return '254' + digits.slice(1);
        if (/^254[17]\d{8}$/.test(digits)) return digits;
        if (/^[17]\d{8}$/.test(digits)) return '254' + digits;
        return null;
    }

    // Standard Payment
    window.pay = async function (amount, btn) {
        clearStatus();
        const normalized = normalizePhone(phoneInput.value.trim());
        if (!normalized) {
            phoneError.textContent = 'Enter a valid number.';
            phoneError.classList.remove('hidden');
            return;
        }

        lockUI('Sending...');
        try {
            const res = await fetch(BACKEND_REGISTER, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ phone: normalized, amount, mac: clientMac, router_ip: routerIp })
            });
            const data = await res.json();
            if (!res.ok || data.error) {
                showStatus(data.error || 'Request failed.', 'error');
                unlockUI();
            } else {
                showStatus('STK Push sent! Enter your PIN.', 'success');
                lockUI('Waiting...');
                pollStatus();
            }
        } catch (e) {
            showStatus('Connection error.', 'error');
            unlockUI();
        }
    };

    // Polling after payment
    function pollStatus() {
        let attempts = 0;
        const interval = setInterval(async () => {
            attempts++;
            try {
                const res = await fetch(`${BACKEND_STATUS}?mac=${clientMac}`);
                const data = await res.json();
                if (data.status === 'active' && data.minutes_left > 0) {
                    clearInterval(interval);
                    showStatus(`🎉 Payment Successful! You are online.`, 'success');
                    lockUI('Connected');
                    setTimeout(() => {
                        window.location.href = `http://hotspot.wifi/login?username=${clientMac}&password=${clientMac}`;
                    }, 2000);
                }
            } catch (e) {}
            if (attempts >= 20) {
                clearInterval(interval);
                showStatus('Payment timed out. Please reconnect.', 'error');
                unlockUI();
            }
        }, 3000);
    }

    // Pay for TV Logic
    window.fetchDevices = async function() {
        const list = document.getElementById('device-list');
        list.innerHTML = 'Loading...';
        try {
            const res = await fetch(BACKEND_DEVICES);
            const devices = await res.json();
            list.innerHTML = devices.map(d => 
                `<div onclick="document.getElementById('tv-mac').value='${d.mac}'" class="cursor-pointer hover:bg-slate-700 p-1 rounded flex justify-between">
                    <span>${d.name}</span> <span class="font-mono text-slate-500">${d.mac}</span>
                </div>`
            ).join('');
        } catch (e) {
            list.innerHTML = 'Failed to load devices.';
        }
    }

    window.payForTV = async function() {
        const mac = document.getElementById('tv-mac').value.trim().toUpperCase();
        const amount = document.getElementById('tv-package').value;
        const phone = normalizePhone(document.getElementById('tv-phone').value.trim());
        
        if (!mac || !amount || !phone) {
            alert("Please fill all fields correctly.");
            return;
        }
        
        // We reuse the standard register endpoint!
        try {
            const res = await fetch(BACKEND_REGISTER, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ phone, amount: parseFloat(amount), mac, router_ip: routerIp })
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
    window.reconnectUser = async function() {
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
                alert("Reconnected! Reloading...");
                window.location.href = `http://hotspot.wifi/login?username=${clientMac}&password=${clientMac}`;
            } else {
                alert(data.message || "No active package found.");
            }
        } catch (e) {
            alert("Connection error.");
        }
    };

    window.forceReconnect = function() {
        window.location.href = `http://hotspot.wifi/login?username=${clientMac}&password=${clientMac}`;
    };
})();