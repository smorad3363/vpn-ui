function initSales({ root, labels }) {
    const gibibyte = 1024 ** 3;
    const api = basePath + 'panel/sales';
    const dateFormat = new Intl.DateTimeFormat(document.documentElement.lang || undefined, {
        dateStyle: 'medium', timeStyle: 'short', timeZone: 'Asia/Tehran'
    });

    function operationKey() {
        const value = crypto.getRandomValues(new Uint8Array(16));
        value[6] = (value[6] & 15) | 64;
        value[8] = (value[8] & 63) | 128;
        const hex = Array.from(value, byte => byte.toString(16).padStart(2, '0')).join('');
        return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join('-');
    }

    async function request(path, data) {
        const options = { credentials: 'same-origin', cache: 'no-store' };
        if (data !== undefined) {
            options.method = 'POST';
            options.headers = { 'Content-Type': 'application/json', 'X-Requested-With': 'XMLHttpRequest' };
            options.body = JSON.stringify(data);
        }
        const response = await fetch(api + path, options);
        const result = await response.json();
        if (!result.success) throw new Error(result.msg || labels.failed);
        return result.obj;
    }

    return new Vue({
        el: '#app',
        delimiters: ['[[', ']]'],
        mixins: [MediaQueryMixin],
        data: {
            themeSwitcher, root, labels, api, pageTitle: labels.title, pageClass: 'sales-page',
            view: 'operators', message: '', failed: false, busy: false, timer: null, operation: null,
            modes: ['allocated', 'metered', 'accounts'], operators: [], policies: [], frozen: {},
            policy: {}, products: [], wallets: [], accounts: [], quote: null,
            order: { key: operationKey(), email: '', months: 1, single: null, inbounds: [], allocated: {} },
            profile: null, profileProducts: [], freezeForm: null, action: null, codes: null,
            ownership: { accountId: null, userId: null, reason: '' },
            credit: { unit: '', amount: 0, reason: '', key: operationKey() },
            recovery: null, events: [], emptyEvents: false, filters: {}
        },
        computed: {
            initialUnits() {
                if (!this.profile || this.profile.userId) return [];
                if (this.profile.mode !== 'accounts') return ['bytes'];
                return [...new Set(this.profileProducts.filter(product =>
                    this.profile.inbounds.includes(product.inboundId) && product.deviceLimit
                ).map(product => product.protocol))];
            }
        },
        methods: {
            async run(work, notify = false) {
                this.busy = true;
                this.failed = false;
                this.message = '';
                try {
                    const value = await work();
                    if (notify) this.message = labels.complete;
                    return value;
                } catch (error) {
                    this.message = error.message || labels.failed;
                    this.failed = true;
                } finally {
                    this.busy = false;
                }
            },
            policyFor(id) { return this.policies.find(policy => policy.userId === id) || {}; },
            modeLabel(mode) { return labels[mode] || labels.legacy; },
            months(mask) { return [1, 2, 3].filter(month => mask & (1 << (month - 1))); },
            unitName(unit) { return unit === 'bytes' ? labels.gb : unit; },
            money(amount, unit) {
                const value = unit === 'bytes' ? amount / gibibyte : amount;
                return new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(value) + ' ' + this.unitName(unit);
            },
            date(time) { return time ? dateFormat.format(new Date(time)) : '—'; },
            deviceLabel(product) { return product.deviceLimit ? product.deviceLimit + ' ' + labels[product.limitUnit] : labels.inherited; },
            byProtocol(products) {
                const groups = {};
                for (const product of products) {
                    if (!groups[product.protocol]) groups[product.protocol] = [];
                    groups[product.protocol].push(product);
                }
                return groups;
            },
            async refresh() {
                if (root) {
                    const value = await request('/operators');
                    this.operators = value.users || [];
                    this.policies = value.policies || [];
                    this.frozen = Object.fromEntries((value.freezes || []).map(freeze => [freeze.userId, freeze]));
                    return;
                }
                const value = await request('/me');
                this.policy = value.policy;
                this.products = value.products || [];
                this.wallets = value.wallets || [];
                this.accounts = value.accounts || [];
                if (!this.months(this.policy.terms).includes(this.order.months)) this.order.months = this.months(this.policy.terms)[0];
            },
            editProfile(id) {
                return this.run(async () => {
                    const value = await request('/profile/' + id);
                    const user = value.user || {};
                    this.profileProducts = value.products || [];
                    this.wallets = value.wallets || [];
                    this.accounts = value.accounts || [];
                    this.profile = {
                        userId: id, username: user.username || '', password: '', nickname: user.nickname || '',
                        enable: id ? user.enable : true, telegramId: value.telegramId || 0,
                        mode: value.policy && value.policy.mode || 'allocated',
                        terms: this.months(value.policy && value.policy.terms || 7),
                        inbounds: (value.grants || []).map(grant => grant.inboundId),
                        hosts: Object.fromEntries(this.profileProducts.map(product => [product.inboundId, product.host || ''])),
                        initial: {}, reason: ''
                    };
                    this.credit = { unit: this.wallets[0] && this.wallets[0].unit || '', amount: 0, reason: '', key: operationKey() };
                    this.action = null;
                });
            },
            saveProfile() {
                return this.run(async () => {
                    const { inbounds, hosts, terms, initial, ...form } = this.profile;
                    form.grants = inbounds.map(inboundId => ({ inboundId, host: hosts[inboundId] || '' }));
                    form.terms = terms.reduce((mask, month) => mask | 1 << (month - 1), 0);
                    form.initial = Object.fromEntries(this.initialUnits.map(unit => [
                        unit, Number(initial[unit] || 0) * (unit === 'bytes' ? gibibyte : 1)
                    ]));
                    const saved = await request('/profile', form);
                    await this.refresh();
                    await this.editProfile(saved.userId);
                }, true);
            },
            adjustCredit() {
                return this.run(async () => {
                    const { key, unit, reason, amount } = this.credit;
                    await request('/credit', { key, unit, reason, userId: this.profile.userId, delta: amount * (unit === 'bytes' ? gibibyte : 1) });
                    await this.editProfile(this.profile.userId);
                }, true);
            },
            assignOwner() {
                return this.run(async () => {
                    await request('/owner', this.ownership);
                    this.ownership = { accountId: null, userId: null, reason: '' };
                }, true);
            },
            loadCodes(id) {
                this.codes = null;
                return this.run(async () => { this.codes = await request('/codes/' + id) || []; });
            },
            openFreeze(user) {
                return this.run(async () => {
                    const { count } = await request('/freeze/' + user.id);
                    this.freezeForm = { userId: user.id, username: user.username, count, freeze: !this.frozen[user.id], services: false, preserveTime: false, reason: '' };
                });
            },
            submitFreeze() {
                return this.run(async () => {
                    await request('/freeze', this.freezeForm);
                    this.freezeForm = null;
                    await this.refresh();
                }, true);
            },
            orderPayload() {
                const inbounds = this.policy.mode === 'accounts' ? [this.order.single] : this.order.inbounds;
                const protocols = new Set(this.products.filter(product => inbounds.includes(product.inboundId)).map(product => product.protocol));
                const allocated = {};
                if (this.policy.mode === 'allocated') {
                    for (const protocol of protocols) allocated[protocol] = Number(this.order.allocated[protocol] || 0) * gibibyte;
                }
                return { key: this.order.key, email: this.order.email, months: this.order.months, inbounds, allocated };
            },
            getQuote() {
                return this.run(async () => { this.quote = await request('/quote', this.orderPayload()); });
            },
            createSale() {
                return this.run(async () => {
                    const order = await request('/create', this.orderPayload());
                    this.order.key = operationKey();
                    this.order.email = '';
                    this.quote = null;
                    this.operation = order.key;
                    await this.refresh();
                    this.message = labels[order.status] || labels.preparing;
                    this.poll();
                });
            },
            poll() {
                clearTimeout(this.timer);
                this.timer = setTimeout(async () => {
                    if (!this.operation) return;
                    try {
                        const value = await request('/operation/' + this.operation);
                        this.message = labels[value.status] || labels.preparing;
                        if (value.status === 'complete' || value.status === 'failed') {
                            this.failed = value.status === 'failed';
                            this.operation = null;
                            if (root && this.profile) await this.editProfile(this.profile.userId);
                            else await this.refresh();
                            return;
                        }
                    } catch (error) {
                        this.message = error.message;
                    }
                    this.poll();
                }, 3000);
            },
            actionable(item) { return !['preparing', 'settling'].includes(item.account.status); },
            openAction(item, action) {
                const account = item.account;
                this.action = {
                    action, email: account.email, mode: account.mode, accountId: account.accountId, key: operationKey(),
                    months: action === 'renew' ? this.months(this.policy.terms)[0] : 0,
                    preserveTime: false, shares: account.shares || [], allocated: {}, reason: ''
                };
            },
            submitAction() {
                return this.run(async () => {
                    const { shares, mode, email, allocated, ...form } = this.action;
                    form.allocated = Object.fromEntries(Object.entries(allocated).filter(([, amount]) => amount > 0)
                        .map(([protocol, amount]) => [protocol, amount * gibibyte]));
                    const result = await request('/action', form);
                    this.action = null;
                    if (root) await this.editProfile(this.profile.userId);
                    else await this.refresh();
                    if (result.status === 'settling') {
                        this.operation = result.key;
                        this.message = labels.settling;
                        this.poll();
                    }
                });
            },
            loadEvents(view) {
                this.view = view;
                return this.run(async () => {
                    const query = new URLSearchParams(Object.entries(this.filters).filter(([key, value]) => key !== 'date' && value));
                    if (this.filters.date) query.set('since', Date.parse(this.filters.date + 'T00:00:00+03:30'));
                    this.events = await request('/' + view + '?' + query) || [];
                    this.emptyEvents = !this.events.length;
                });
            },
            loadRecovery() {
                this.view = 'recovery';
                return this.run(async () => { this.recovery = await request('/recovery'); });
            },
            saveRecovery() {
                return this.run(() => request('/recovery/settings', this.recovery.settings), true);
            },
            runRecovery(create) {
                return this.run(async () => {
                    await request('/recovery/run', { create });
                    this.message = labels.preparing;
                });
            }
        },
        async mounted() {
            await this.run(() => this.refresh());
            const params = new URLSearchParams(location.search);
            if (root && params.get('view') === 'recovery') await this.loadRecovery();
            const target = params.get('operator');
            if (root && target && this.operators.some(user => user.id === Number(target) && user.isReseller)) {
                await this.editProfile(Number(target));
                document.getElementById('operator-' + target)?.scrollIntoView();
            }
        },
        beforeDestroy() { clearTimeout(this.timer); }
    });
}
