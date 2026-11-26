function loginBody(request) {
    const email = request.headersIn['X-Demo-Account'];
    if (!email || !Object.prototype.hasOwnProperty.call(demoAccounts, email)) return '';
    return JSON.stringify({ email, password: demoAccounts[email] });
}

export default { loginBody };
