import { check, sleep } from 'k6';
import exec from 'k6/execution';
import grpc from 'k6/net/grpc';
import { Counter, Trend } from 'k6/metrics';
import { journeyThresholds, recordJourney } from './journey-results.js';
import { loadProfile } from './load-profiles.js';

const root = __ENV.K6_REPO_ROOT || '/repo';
const target = __ENV.K6_GRPC_SERVICE || 'all';
const profile = __ENV.LOAD_PROFILE || 'smoke';
const vus = Number(__ENV.K6_ACTIVE_USERS || 10);
const pause = Number(__ENV.K6_THINK_TIME || 1);
const timeout = __ENV.K6_GRPC_TIMEOUT || '30s';
if (!['all', 'scoring', 'bureau'].includes(target) ||
    !Number.isInteger(vus) || vus < 2 || !Number.isFinite(pause) || pause < 0) {
  throw new Error('Use all, scoring or bureau with at least 2 virtual users and nonnegative think time.');
}
const scoreFixtures = JSON.parse(open(`${root}/seed/scoring/personas.json`)).cases;
const endpoints = {
  scoring: [__ENV.K6_SCORING_ADDR || 'scoring:50051', 'proto/scoring/scoring.proto'],
  bureau: [__ENV.K6_BUREAU_ADDR || 'bureau-mocks:50053', 'proto/bureau/bureau.proto'],
};

const elapsed = new Trend('dependency_rpc_ms', true);
const journeys = new Counter('dependency_journeys');
const clients = {};
for (const [service, [address, ...contracts]] of Object.entries(endpoints)) {
  if (target === 'all' || target === service) {
    const client = new grpc.Client();
    client.load([root], ...contracts);
    clients[service] = { client, address, connected: false };
  }
}

const load = loadProfile(profile, vus);
export const options = {
  scenarios: {
    [profile]: {
      ...load,
      gracefulStop: '150s',
      ...(load.executor === 'ramping-vus' ? { gracefulRampDown: '150s' } : {}),
      ...(profile === 'smoke' ? { maxDuration: '150s' } : {}),
    },
  },
  thresholds: { checks: ['rate==1'], ...journeyThresholds([target]) },
};

function invoke(service, method, input, valid) {
  const connection = clients[service];
  if (!connection.connected) {
    connection.client.connect(connection.address, { plaintext: true, timeout: '5s' });
    connection.connected = true;
  }
  const began = Date.now();
  const response = connection.client.invoke(method, input, { timeout, tags: { dependency: service } });
  elapsed.add(Date.now() - began, { dependency: service, rpc: method });
  if (!check(response, { [method]: result => result.status === grpc.StatusOK && valid(result.message) })) {
    throw new Error(`${method} returned gRPC status ${response.status} or an unexpected payload`);
  }
  return response.message;
}

function scoring(iteration) {
  const fixture = scoreFixtures[iteration % scoreFixtures.length];
  invoke('scoring', 'smartcredit.scoring.ScoringService/Score', fixture.request, response =>
    response.modelVersion && (!fixture.expected.score || response.score === fixture.expected.score));
}

function bureau() {
  const input = { inn: '7707083893' };
  const service = 'smartcredit.bureau.BureauService';
  invoke('bureau', `${service}/GetCompanyProfile`, input, response => !!response);
  invoke('bureau', `${service}/GetCreditHistory`, input, response => !!response);
  invoke('bureau', `${service}/GetAssessmentSources`,
    { ...input, asOf: new Date().toISOString() }, response => !!response.sourcesJson);
}

export default function () {
  const iteration = exec.scenario.iterationInTest;
  recordJourney(target, journeys, () => {
    if (clients.scoring) scoring(iteration);
    if (clients.bureau) bureau();
  });
  sleep(pause);
}
