(() => {
    const drawer = document.getElementById('panel-alerts');
    const bell = document.querySelector('.panel-alert-bell');
    if (!drawer || !bell) return;
    const count = document.getElementById('panel-alert-count');
    const rows = document.getElementById('panel-alert-rows');
    const api = drawer.dataset.api;
    const time = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short', timeZone: 'Asia/Tehran' });
    const text = (tag, value, parent) => {
        const node = document.createElement(tag);
        node.textContent = value;
        parent.append(node);
        return node;
    };

    async function refresh() {
        try {
            const response = await fetch(api + '/alerts', { cache: 'no-store', credentials: 'same-origin' });
            const { obj, success } = await response.json();
            if (!success || !obj) return;
            const alerts = obj.alerts || [];
            const unseen = alerts.filter(alert => !alert.seen).length;
            count.textContent = String(unseen);
            count.hidden = !unseen;
            bell.classList.toggle('panel-alert-critical', alerts.some(alert => alert.severity >= 4));
            if (!drawer.open) return;
            rows.replaceChildren();
            if (!alerts.length) {
                text('p', drawer.dataset.empty, rows);
                return;
            }
            for (const alert of alerts) {
                const row = text('article', '', rows);
                row.className = 'panel-alert-row';
                row.dataset.level = alert.severity;
                const name = obj.names[String(alert.userId)];
                const wallet = (obj.wallets || []).find(item => item.userId === alert.userId && item.unit === alert.unit);
                if (wallet && alert.kind === 'balance') {
                    const balance = wallet.unit === 'bytes' ? (wallet.balance / 1024 ** 3).toFixed(2) + ' GB' : wallet.balance;
                    text('strong', [name, wallet.unit, drawer.dataset.remaining + ' ' + balance].filter(Boolean).join(' · '), row);
                } else {
                    text('strong', alert.detail, row);
                }
                text('time', time.format(alert.at), row);
                if (alert.occurrences > 1) text('small', '× ' + alert.occurrences, row);
                if (alert.kind !== 'openvpn-order') {
                    const link = text('a', drawer.dataset.title, row);
                    link.href = alert.userId ? api + '?operator=' + alert.userId : drawer.dataset.telegram;
                }
                if (!alert.seen) {
                    const mark = text('button', drawer.dataset.seen, row);
                    mark.type = 'button';
                    mark.className = 'ant-btn';
                    mark.addEventListener('click', async () => {
                        await fetch(api + '/seen', {
                            method: 'POST', credentials: 'same-origin',
                            headers: { 'Content-Type': 'application/json' },
                            body: JSON.stringify({ key: alert.key })
                        });
                        await refresh();
                    });
                }
            }
        } catch {
            // A disconnected dashboard retries when it becomes reachable.
        }
    }

    function closeDrawer() {
        if (drawer.open) drawer.close();
    }
    const close = document.getElementById('panel-alert-close');
    if (close) close.addEventListener('click', closeDrawer);
    drawer.addEventListener('cancel', (event) => {
        event.preventDefault();
        closeDrawer();
    });
    let startedOutside = false;
    const outside = (event) => {
        const rect = drawer.getBoundingClientRect();
        return event.target === drawer && (event.clientX < rect.left || event.clientX > rect.right ||
            event.clientY < rect.top || event.clientY > rect.bottom);
    };
    drawer.addEventListener('pointerdown', (event) => { startedOutside = outside(event); });
    drawer.addEventListener('click', (event) => {
        if (startedOutside && outside(event)) closeDrawer();
        startedOutside = false;
    });
    bell.addEventListener('click', () => {
        if (!drawer.open) drawer.showModal();
        refresh();
    });
    refresh();
    setInterval(refresh, 30000);
})();
