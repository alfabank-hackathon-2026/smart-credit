import { check, sleep } from 'k6';
import crypto from 'k6/crypto';
import exec from 'k6/execution';
import http from 'k6/http';
import { Counter, Trend } from 'k6/metrics';
import { journeyThresholds, recordJourney } from './journey-results.js';
import { loadProfile } from './load-profiles.js';

const base = (__ENV.BASE_URL || 'http://127.0.0.1:8000').replace(/\/$/, '');
const profile = __ENV.LOAD_PROFILE || 'smoke';
const httpMode = __ENV.K6_HTTP_MODE || 'client';
const product = __ENV.K6_PRODUCT_ID;
const creditFlow = __ENV.K6_CREDIT_FLOW === '1';
const contractFlow = creditFlow && __ENV.K6_CREDIT_FINISH === 'contract';
const emails = (__ENV.K6_CLIENT_EMAILS || 'client@smart-credit.test,ip@smart-credit.test').split(',');
const password = __ENV.K6_CLIENT_PASSWORD;
const httpTimeout = __ENV.K6_HTTP_TIMEOUT || '20s';
const vuCount = Number(__ENV.K6_ACTIVE_USERS || 50);
const creditVUs = Number(__ENV.K6_CREDIT_VUS || vuCount);
const pause = Number(__ENV.K6_THINK_TIME || 1);

if (!password || emails.length < 2 || new Set(emails).size !== emails.length) {
  throw new Error('Set K6_CLIENT_PASSWORD and use distinct demo accounts in K6_CLIENT_EMAILS.');
}
if (!Number.isInteger(vuCount) || vuCount < 2 || !Number.isFinite(pause) || pause < 0) {
  throw new Error('K6_ACTIVE_USERS must be an integer >=2 and K6_THINK_TIME must be >=0.');
}
if (product && !/^[0-9a-f-]{36}$/i.test(product)) {
  throw new Error('K6_PRODUCT_ID must be the UUID of a seeded product.');
}
if (creditFlow && (!product || !__ENV.K6_ANALYST_PASSWORD)) {
  throw new Error('The credit-flow scenario requires a seeded product and K6_ANALYST_PASSWORD.');
}
if (__ENV.K6_CREDIT_VUS && (!creditFlow || profile !== 'normal' ||
    !Number.isInteger(creditVUs) || creditVUs < 1 || creditVUs > vuCount)) {
  throw new Error('K6_CREDIT_VUS requires the normal credit profile and must be between 1 and K6_ACTIVE_USERS.');
}
if (!['client', 'auth'].includes(httpMode) || (httpMode === 'auth' && (creditFlow || product))) {
  throw new Error('K6_HTTP_MODE must be client or auth. Auth mode uses only session endpoints.');
}

const businessErrors = new Counter('business_4xx');
const transportErrors = new Counter('http_transport_errors');
const journeys = new Counter('completed_journeys');
const submissions = new Counter('credit_submissions');
const documents = new Counter('credit_info_responses');
const decisionTime = new Trend('credit_submit_to_bank_outcome_ms', true);
const disbursementTime = new Trend('credit_submit_to_disbursement_ms', true);
const disbursements = new Counter('credit_disbursements');
const statusOK = http.expectedStatuses({ min: 200, max: 299 }, 409, 422);
const pendingCaseStatuses = http.expectedStatuses(200, 404);
const publicDecisionStatuses = {
  OFFER: 'OFFER_AVAILABLE', COUNTER_OFFER: 'OFFER_AVAILABLE',
  MANUAL_REVIEW: 'UNDER_REVIEW', REJECTED: 'REJECTED',
};

const creditKind = contractFlow ? 'contract' : 'credit';
const clientKind = product ? 'draft' : 'read';
const expectedJourneys = httpMode === 'auth' ? ['auth'] : creditFlow ? [creditKind] : [clientKind];
if (creditFlow && creditVUs < vuCount) expectedJourneys.push('read');

const load = loadProfile(profile, vuCount);

export const options = {
  scenarios: {
    [profile]: {
      ...load,
      ...(creditFlow ? { gracefulStop: '130s', ...(profile === 'smoke' ? { maxDuration: '150s' } : {}) } : {}),
      ...(creditFlow && load.executor === 'ramping-vus' ? { gracefulRampDown: '130s' } : {}),
    },
  },
  thresholds: {
    [`http_req_duration{scope:${httpMode === 'auth' ? 'auth' : 'api'}}`]: ['p(95)<=1000'],
    http_req_failed: ['rate<0.01'],
    checks: ['rate==1'],
    ...journeyThresholds(expectedJourneys),
    ...(creditFlow ? { credit_submissions: ['count>0'] } : {}),
    ...(creditFlow && !contractFlow ? { credit_info_responses: ['count>0'] } : {}),
    ...(contractFlow ? { credit_disbursements: ['count>0'] } : {}),
  },
  systemTags: ['scenario', 'method', 'name', 'status', 'error_code', 'expected_response'],
};

function request(method, path, name, status, token, body = null, extra = {}, multipart = false) {
  const expected = Array.isArray(status) ? status : [status];
  const headers = {
    ...(body === null || multipart ? {} : { 'Content-Type': 'application/json' }),
    ...(token ? { Authorization: `Bearer ${token}` } : {}),
    ...extra,
  };
  const payload = body === null || multipart ? body : JSON.stringify(body);
  const category = name.split('.', 1)[0];
  const scope = ['auth', 'setup'].includes(category) ? category : 'api';
  const response = http.request(method, base + path, payload, {
    headers, tags: { name, scope }, timeout: httpTimeout,
    redirects: 0, responseCallback: Array.isArray(status) ? pendingCaseStatuses : statusOK,
  });
  if (response.status === 409 || response.status === 422) businessErrors.add(1, { name });
  if (!check(response, { [`${name} returned ${expected.join('/')}`]: result => expected.includes(result.status) })) {
    if (response.status === 0) {
      const errorCode = String(response.error_code);
      transportErrors.add(1, { name, error_code: errorCode });
      throw new Error(`${name}: no HTTP response (${response.error || 'transport error'}, k6 code ${errorCode}, timeout ${httpTimeout}); expected ${expected.join('/')}`);
    }
    let reason = '';
    if (response.headers['Content-Type']?.includes('application/problem+json')) {
      const { code, detail } = response.json();
      reason = ` (${code}: ${detail})`;
    }
    throw new Error(`${name}: HTTP ${response.status}, expected ${expected.join('/')}${reason}`);
  }
  return response;
}

export function setup() {
  if (httpMode === 'auth') return {};
  const clients = emails.map(email => login(email, password));
  if (product) {
    const maxVUs = load.vus ?? Math.max(...load.stages.map(stage => stage.target));
    const writingVUs = __ENV.K6_CREDIT_VUS ? creditVUs : maxVUs;
    const missingProfiles = [];
    clients.slice(0, writingVUs).forEach((session, index) => {
      const company = request('GET', '/api/client/company', 'setup.company', [200, 404], session.token);
      if (company.status === 404) missingProfiles.push(emails[index]);
    });
    if (missingProfiles.length) {
      throw new Error(`Missing company profiles for ${missingProfiles.join(', ')}. Save their synthetic profiles before running a write scenario.`);
    }
  }
  return {
    clients,
    analyst: creditFlow ? login(analystEmail, __ENV.K6_ANALYST_PASSWORD) : null,
  };
}

const analystEmail = __ENV.K6_ANALYST_EMAIL || 'analyst@smart-credit.test';
let session;
let analystSession;

function login(email, secret) {
  const response = request('POST', '/api/auth/login', 'auth.login', 200, null, { email, password: secret });
  return { token: response.json('access_token'), ttl: response.json('expires_in'), issued: Date.now() };
}

function activeSession(session, email, secret) {
  return Date.now() >= session.issued + (session.ttl - 30) * 1000 ? login(email, secret) : session;
}

function authJourney(email) {
  login(email, password);
  try {
    const token = request('POST', '/api/auth/refresh', 'auth.refresh', 200, null).json('access_token');
    request('GET', '/api/auth/me', 'auth.me', 200, token);
  } finally {
    request('POST', '/api/auth/logout', 'auth.logout', 204, null);
  }
}

function idempotencyKey() {
  const bytes = new Uint8Array(crypto.randomBytes(16));
  bytes[6] = (bytes[6] & 0x0f) | 0x40;
  bytes[8] = (bytes[8] & 0x3f) | 0x80;
  const hex = Array.from(bytes, byte => byte.toString(16).padStart(2, '0')).join('');
  return [hex.slice(0, 8), hex.slice(8, 12), hex.slice(12, 16), hex.slice(16, 20), hex.slice(20)].join('-');
}

function createDraft(token) {
  const created = request('POST', '/api/client/applications', 'draft.create', 201, token,
    { product_id: product }, { 'Idempotency-Key': idempotencyKey() }).json();
  const path = `/api/client/applications/${created.id}`;
  return { path, id: created.id, version: created.version };
}

function editDraft(path, version, token) {
  return request('PATCH', path, 'draft.edit', 200, token, {
    amount: { amount_kopecks: 100000000, currency: 'RUB' },
    term_months: 12,
    purpose: 'WORKING_CAPITAL',
  }, { 'If-Match': `"${version}"`, 'Content-Type': 'application/merge-patch+json' }).json();
}

function draftJourney(token) {
  const draft = createDraft(token);
  let version = draft.version;
  try {
    version = editDraft(draft.path, version, token).version;
  } finally {
    request('DELETE', draft.path, 'draft.delete', 204, token, null, { 'If-Match': `"${version}"` });
  }
}

function respondWithDocuments(path, info, token) {
  const ids = info.requirements.map(requirement => {
    if (requirement.kind !== 'DOCUMENT') {
      throw new Error(`Expected a document requirement for the seeded profile, got ${requirement.kind}`);
    }
    return request('POST', `${path}/documents`, 'credit.document', 201, token, {
      document_type: requirement.accepted_document_types[0],
      requirement_id: requirement.id,
      coverage_from: requirement.period.from,
      coverage_to: requirement.period.to,
      file: http.file('Smart Credit Q1 synthetic document', 'load-test.txt', 'text/plain'),
    }, { 'Idempotency-Key': idempotencyKey() }, true).json('id');
  });
  request('POST', `${path}/info`, 'credit.provide_info', 202, token,
    { request_id: info.id, document_ids: ids }, { 'Idempotency-Key': idempotencyKey() });
  documents.add(1);
}

function waitForClientStatus(path, status, token, deadline, action) {
  while (Date.now() < deadline) {
    const app = request('GET', path, 'credit.client_case', 200, token).json();
    if (app.status === status && (!action || app.allowed_actions.includes(action))) return app;
    sleep(2);
  }
  check(null, { [`client application reached ${status}`]: () => false });
  throw new Error(`Timed out waiting for client status ${status}`);
}

function finishContract(draft, casePath, state, token, analyst, deadline) {
  if (state.status === 'REJECTED') {
    check(null, { 'contract fixture produced an offer': () => false });
    throw new Error('The bank rejected the seeded contract scenario');
  }
  if (state.status === 'MANUAL_REVIEW') {
    const commandHeaders = version => ({ 'If-Match': `"${version}"`, 'Idempotency-Key': idempotencyKey() });
    const taken = request('POST', `${casePath}/take`, 'credit.take', 200, analyst, null,
      commandHeaders(state.version)).json();
    const assessment = request('GET', `${casePath}/assessment`, 'credit.bank_assessment', 200, analyst).json('assessment');
    const candidate = assessment?.candidates?.[0];
    if (!check(candidate, { 'bank assessment provided an eligible candidate': value => !!value })) {
      throw new Error('Assessment did not provide an offer candidate for the seeded company');
    }
    const schedule = candidate.schedule;
    request('POST', `${casePath}/decision`, 'credit.approve', 200, analyst, {
      outcome: 'COUNTER',
      comment: 'Синтетический сценарий нагрузочного тестирования Q1',
      public_reason: 'Демо-условия по результатам оценки денежного потока',
      offer: {
        product_id: candidate.product_id,
        amount: { amount_kopecks: schedule.amount_kopecks, currency: 'RUB' },
        term_months: schedule.term_months,
        rate_bps: schedule.rate_bps,
      },
    }, commandHeaders(taken.version));
  }
  const offer = waitForClientStatus(draft.path, 'OFFER_AVAILABLE', token, deadline, 'ACCEPT_OFFER').offer;
  request('POST', `${draft.path}/offer/accept`, 'credit.accept', 202, token, { offer_id: offer.id },
    { 'Idempotency-Key': idempotencyKey() });
  waitForClientStatus(draft.path, 'FORMALIZING', token, deadline, 'SIGN');
  request('POST', `${draft.path}/sign`, 'credit.sign', 202, token, { offer_id: offer.id },
    { 'Idempotency-Key': idempotencyKey() });
  waitForClientStatus(draft.path, 'DISBURSED', token, deadline);
  disbursements.add(1);
}

function creditJourney(token, analystToken) {
  const draft = createDraft(token);
  const edited = editDraft(draft.path, draft.version, token);
  if (contractFlow) {
    request('PUT', `${draft.path}/assessment-input`, 'credit.assessment_input', 200, token,
      { schema_version: 1, preferences: { minimum_useful_amount_kopecks: 100000000, priority: 'KEEP_AMOUNT' } },
      { 'If-Match': `"${edited.version}"` });
  }
  const began = Date.now();
  request('POST', `${draft.path}/submit`, 'credit.submit', 200, token, {},
    { 'Idempotency-Key': idempotencyKey() });
  submissions.add(1);

  const casePath = `/api/backoffice/applications/${draft.id}`;
  const deadline = began + 120000;
  let answeredRequest;
  while (Date.now() < deadline) {
    const response = request('GET', casePath, 'credit.bank_case', [200, 404], analystToken);
    const state = response.status === 200 ? response.json() : null;
    if (state && Object.prototype.hasOwnProperty.call(publicDecisionStatuses, state.status)) {
      waitForClientStatus(draft.path, publicDecisionStatuses[state.status], token, deadline);
      decisionTime.add(Date.now() - began);
      if (contractFlow) {
        finishContract(draft, casePath, state, token, analystToken, deadline);
        disbursementTime.add(Date.now() - began);
      }
      request('GET', '/api/backoffice/applications?limit=10', 'credit.bank_queue', 200, analystToken);
      request('GET', `${casePath}/audit?limit=10`, 'credit.bank_audit', 200, analystToken);
      request('GET', `${draft.path}/timeline?limit=10`, 'credit.timeline', 200, token);
      return;
    }
    if (state?.status === 'NEEDS_INFO') {
      const app = request('GET', draft.path, 'credit.client_case', 200, token).json();
      const info = app.info_request;
      if (app.status === 'NEEDS_INFO' && info?.requirements?.length && info.id !== answeredRequest) {
        respondWithDocuments(draft.path, info, token);
        answeredRequest = info.id;
      }
    }
    sleep(2);
  }
  check(null, { 'credit decision became available within 120s': () => false });
  throw new Error('Timed out waiting for the bank to process the application');
}

function clientJourney(sessions, account, kind) {
  session = activeSession(session || sessions.clients[account], emails[account], password);
  const token = session.token;
  const catalog = request('GET', '/api/client/products?purpose=WORKING_CAPITAL', 'catalog.list', 200, token);
  const items = catalog.json('items');
  if (!check(items, { 'published catalog is populated': products => Array.isArray(products) && products.length > 0 })) {
    throw new Error('Seed the bank catalog and wait for publication before starting k6.');
  }
  if (exec.vu.iterationInScenario % 2 === 0) {
    request('GET', `/api/client/products/${items[0].id}`, 'catalog.product', 200, token);
  } else {
    request('GET', '/api/client/applications?limit=10', 'application.list', 200, token);
  }
  if (kind === creditKind) {
    analystSession = activeSession(analystSession || sessions.analyst, analystEmail, __ENV.K6_ANALYST_PASSWORD);
    creditJourney(token, analystSession.token);
  } else if (kind === 'draft') {
    draftJourney(token);
  }
}

export default function (sessions) {
  const account = (exec.vu.idInTest - 1) % emails.length;
  if (httpMode === 'auth') {
    recordJourney('auth', journeys, () => authJourney(emails[account]));
  } else {
    let kind = 'read';
    if (creditFlow && (!__ENV.K6_CREDIT_VUS || exec.vu.idInTest <= creditVUs)) {
      kind = creditKind;
    } else if (!creditFlow && product && exec.vu.iterationInScenario % 4 === 0) {
      kind = 'draft';
    }
    recordJourney(kind, journeys, () => clientJourney(sessions, account, kind));
  }
  sleep(pause);
}
