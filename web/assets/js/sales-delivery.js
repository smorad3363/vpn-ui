// Isolated from the legacy Axios form-encoding interceptor.
async function salesDeliveryRequest(base, path, data) {
    const options = {
        credentials: 'same-origin',
        cache: 'no-store',
        headers: {'X-Requested-With': 'XMLHttpRequest'}
    };
    if (data !== undefined) {
        options.method = 'POST';
        options.headers['Content-Type'] = 'application/json';
        options.body = JSON.stringify(data);
    }
    let response, result;
    try {
        response = await fetch(base + 'panel/sales/delivery' + path, options);
        result = await response.json();
    } catch (_) {
        throw new Error('Could not reach delivery settings. Try again.');
    }
    if (!response.ok || !result || !result.success) {
        throw new Error(result && result.msg ? result.msg : 'Delivery request failed');
    }
    return result.obj || {};
}
if (typeof module !== 'undefined') module.exports = salesDeliveryRequest;
