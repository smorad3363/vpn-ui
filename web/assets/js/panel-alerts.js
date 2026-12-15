(() => {
    const drawer = document.getElementById('panel-alerts');
    const bell = document.querySelector('.panel-alert-bell');
    if (!drawer || !bell) return;
    const get = id => document.getElementById('panel-alert-' + id);
    const count = get('count'), rows = get('rows'), unread = get('unread'), archive = get('archive');
    const markAll = get('mark-all'), error = get('error'), pages = get('pages');
    const prev = get('prev'), next = get('next'), pageLabel = get('page');
    const api = drawer.dataset.api;
    const time = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'short', timeZone: 'Asia/Tehran' });
    const expanded = new Set();
    let view = 'unread', page = 1, totalPages = 1, unseen = 0, busy = false, generation = 0;
    const text = (tag, value, parent) => {
        const node = document.createElement(tag);
        node.textContent = value;
        parent.append(node);
        return node;
    };
    function controls() {
        unread.setAttribute('aria-pressed', String(view === 'unread'));
        archive.setAttribute('aria-pressed', String(view === 'archive'));
        markAll.hidden = view === 'archive';
        markAll.disabled = busy || !unseen;
        prev.disabled = busy || page <= 1;
        next.disabled = busy || page >= totalPages;
        unread.disabled = archive.disabled = busy;
    }
    function failure() {
        error.textContent = drawer.dataset.error;
        error.hidden = false;
    }
    async function request(url, options = {}) {
        const response = await fetch(url, { cache: 'no-store', credentials: 'same-origin',
            ...options, headers: { 'X-Requested-With': 'XMLHttpRequest', ...options.headers } });
        if (!response.ok) throw Error('HTTP error');
        const result = await response.json();
        if (!result.success) throw Error('Alert request failed');
        return result.obj;
    }
    const exactTime = new Intl.DateTimeFormat(undefined, { dateStyle: 'medium', timeStyle: 'medium', timeZone: 'Asia/Tehran' });
    function field(dl, label, value, ltr = false) {
        text('dt', label, dl);
        const dd = text('dd', String(value || drawer.dataset.unknown), dl);
        if (ltr) dd.dir = 'ltr';
        return dd;
    }
    function renderDelivery(row, alert, job) {
        row.classList.add('panel-delivery-alert');
        const details = text('details', '', row);
        details.open = expanded.has(alert.key);
        details.addEventListener('toggle', () => {
            if (details.open) expanded.add(alert.key); else expanded.delete(alert.key);
        });
        const summary = text('summary', '', details);
        const heading = text('span', drawer.dataset.deliveryTitle, summary);
        heading.className = 'panel-delivery-title';
        const line = text('span', [job.email, job.botUsername ? '@' + job.botUsername : drawer.dataset.unknown, job.jobId.slice(0, 12)].join(' · '), summary);
        line.className = 'panel-delivery-summary';
        line.dir = 'ltr';
        text('time', exactTime.format(alert.at), summary);
        const body = text('div', '', details);
        body.className = 'panel-delivery-body';
        const reason = text('p', alert.detail.replace(/^OpenVPN delivery inbound \d+, job [0-9a-f]{12}: /, ''), body);
        reason.className = 'panel-delivery-reason'; reason.dir = 'ltr';
        if (/chat not found/i.test(alert.detail)) text('p', drawer.dataset.chatNotFound, body).className = 'panel-delivery-hint';
        const fields = text('dl', '', body);
        field(fields, drawer.dataset.account, job.email, true);
        field(fields, drawer.dataset.bot, job.botUsername ? '@' + job.botUsername : job.botId, true);
        field(fields, drawer.dataset.recipient, job.recipient, true);
        field(fields, drawer.dataset.domain, job.requestHost, true);
        field(fields, drawer.dataset.inbound, job.inboundId + ' · OpenVPN' + (job.transport ? ' · ' + job.transport : ''), true);
        field(fields, drawer.dataset.status, job.state, true);
        field(fields, drawer.dataset.attempts, String(job.attempts), true);
        field(fields, drawer.dataset.job, job.jobId.slice(0, 12), true).title = job.jobId;
        if (job.updatedAt !== alert.at) field(fields, drawer.dataset.reason, job.reason || job.state, true);
        const actions = text('div', '', body); actions.className = 'panel-alert-row-actions panel-delivery-actions';
        if (job.accountId && job.email) {
            const link = text('a', drawer.dataset.viewAccount, actions);
            link.className = 'ant-btn';
            const url = new URL(drawer.dataset.clients, location.href);
            url.searchParams.set('account', job.email);
            url.searchParams.set('accountId', String(job.accountId));
            link.href = url.href;
        }
        if (job.retryable) {
            const retry = text('button', drawer.dataset.retry, actions);
            retry.type = 'button'; retry.className = 'ant-btn panel-delivery-retry';
            retry.addEventListener('click', () => retryJob(job.jobId));
        }
    }
    async function retryJob(id) {
        if (busy || !window.confirm(drawer.dataset.confirmRetry)) return;
        busy = true; ++generation; controls();
        for (const btn of rows.querySelectorAll('button')) btn.disabled = true;
        try {
            await request(api + '/delivery/jobs/retry', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({id}) });
        } catch {
            busy = false; controls();
            for (const btn of rows.querySelectorAll('button')) btn.disabled = false;
            failure(); return;
        }
        busy = false; controls(); await refresh();
        error.textContent = drawer.dataset.retryQueued;
        error.hidden = false;
    }
    async function refresh() {
        if (busy) return;
        const id = ++generation, selected = view;
        try {
            const obj = await request(api + '/alerts?view=' + selected + '&page=' + page);
            if (id !== generation || busy || selected !== view || !obj) return;
            error.hidden = true;
            const alerts = obj.alerts || [];
            unseen = Number(obj.unreadCount) || 0;
            count.textContent = String(unseen);
            count.hidden = !unseen;
            get('unread-count').textContent = String(unseen);
            get('archive-count').textContent = String(Number(obj.archiveCount) || 0);
            bell.classList.toggle('panel-alert-critical', Number(obj.criticalUnread) > 0);
            page = Number(obj.page) || 1;
            totalPages = Math.max(1, Math.ceil((selected === 'archive' ? Number(obj.archiveCount) || 0 : unseen) / (Number(obj.pageSize) || 50)));
            controls();
            if (!drawer.open) return;
            rows.replaceChildren();
            pages.hidden = totalPages <= 1;
            pageLabel.textContent = page + ' / ' + totalPages;
            if (!alerts.length) {
                text('p', selected === 'archive' ? drawer.dataset.archiveEmpty : drawer.dataset.empty, rows).className = 'panel-alert-empty';
                return;
            }
            for (const alert of alerts) {
                // A read item belongs only in archive, including if a stale server returned it.
                if (Boolean(alert.seen) !== (selected === 'archive')) continue;
                const row = text('article', '', rows);
                row.className = 'panel-alert-row' + (alert.seen ? ' is-archived' : '');
                row.dataset.level = alert.severity;
                const name = (obj.names || {})[String(alert.userId)];
                const wallet = (obj.wallets || []).find(item => item.userId === alert.userId && item.unit === alert.unit);
                const job = (obj.deliveryDetails || {})[alert.key];
                if (job) {
                    renderDelivery(row, alert, job);
                } else if (wallet && !alert.seen) {
                    const balance = wallet.unit === 'bytes' ? (wallet.balance / 1024 ** 3).toFixed(2) + ' GB' : wallet.balance;
                    text('strong', [name, wallet.unit, drawer.dataset.remaining + ' ' + balance].filter(Boolean).join(' · '), row);
                } else {
                    text('strong', alert.detail, row);
                }
                if (!job) text('time', time.format(alert.at), row);
                const actions = text('div', '', row);
                actions.className = 'panel-alert-row-actions';
                if (!job) {
                    const link = text('a', drawer.dataset.title, actions);
                    link.href = alert.kind === 'openvpn-delivery' ? drawer.dataset.telegram : (alert.userId ? api + '?operator=' + alert.userId : drawer.dataset.telegram);
                }
                if (!alert.seen) {
                    const mark = text('button', drawer.dataset.seen, actions);
                    mark.type = 'button';
                    mark.className = 'ant-btn';
                    mark.addEventListener('click', () => markSeen({ key: alert.key }));
                }
            }
        } catch {
            if (id === generation && drawer.open) failure();
        }
    }
    async function markSeen(body) {
        if (busy) return;
        busy = true;
        ++generation;
        controls();
        for (const btn of rows.querySelectorAll('button')) btn.disabled = true;
        error.hidden = true;
        try {
            await request(api + '/seen', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
        } catch {
            busy = false;
            controls();
            for (const btn of rows.querySelectorAll('button')) btn.disabled = false;
            failure();
            return;
        }
        busy = false;
        controls();
        for (const btn of rows.querySelectorAll('button')) btn.disabled = false;
        if (body.all) page = 1;
        await refresh();
    }
    function switchView(selected) {
        if (busy) return;
        view = selected; page = 1; totalPages = 1;
        rows.replaceChildren(); pages.hidden = true; error.hidden = true;
        controls(); refresh();
    }
    unread.addEventListener('click', () => switchView('unread'));
    archive.addEventListener('click', () => switchView('archive'));
    markAll.addEventListener('click', () => markSeen({ all: true }));
    prev.addEventListener('click', () => { if (!busy && page > 1) { page--; refresh(); } });
    next.addEventListener('click', () => { if (!busy && page < totalPages) { page++; refresh(); } });
    function closeDrawer() { if (drawer.open) drawer.close(); }
    const close = get('close');
    if (close) close.addEventListener('click', closeDrawer);
    drawer.addEventListener('cancel', event => { event.preventDefault(); closeDrawer(); });
    let startedOutside = false;
    const outside = event => {
        const rect = drawer.getBoundingClientRect();
        return event.target === drawer && (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom);
    };
    drawer.addEventListener('pointerdown', event => { startedOutside = outside(event); });
    drawer.addEventListener('click', event => { if (startedOutside && outside(event)) closeDrawer(); startedOutside = false; });
    bell.addEventListener('click', () => {
        if (!drawer.open) drawer.showModal();
        switchView('unread');
    });
    controls();
    refresh();
    setInterval(refresh, 30000);
})();
