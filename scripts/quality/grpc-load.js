import { check, sleep } from 'k6';
import exec from 'k6/execution';
import grpc from 'k6/net/grpc';
import { Counter, Trend } from 'k6/metrics';
import { journeyThresholds, recordJourney } from './journey-results.js';
import { loadProfile } from './load-profiles.js';

const root = __ENV.K6_REPO_ROOT || '/repo';
const target = __ENV.K6_GRPC_SERVICE || 'all';
const assistantMode = __ENV.K6_ASSISTANT_MODE || 'any';
const profile = __ENV.LOAD_PROFILE || 'smoke';
const vus = Number(__ENV.K6_ACTIVE_USERS || 10);
const pause = Number(__ENV.K6_THINK_TIME || 1);
const timeout = __ENV.K6_GRPC_TIMEOUT || '30s';
if (!['all', 'scoring', 'bureau', 'assistant'].includes(target) ||
    !Number.isInteger(vus) || vus < 2 || !Number.isFinite(pause) || pause < 0) {
  throw new Error('Use all, scoring, bureau or assistant with at least 2 virtual users and nonnegative think time.');
}
if (!['any', 'fallback', 'model'].includes(assistantMode)) {
  throw new Error('K6_ASSISTANT_MODE must be any, fallback or model.');
}
if (assistantMode !== 'any' && target !== 'assistant' && target !== 'all') {
  throw new Error('K6_ASSISTANT_MODE requires K6_GRPC_SERVICE=assistant or all.');
}

const scoreFixtures = JSON.parse(open(`${root}/seed/scoring/personas.json`)).cases;
const assistantFixtures = JSON.parse(open(`${root}/ml/assistant/scenarios.json`));
const helpFixture = JSON.parse(open(`${root}/ml/assistant/tests/fixtures/help-smoke.json`));
const catalogVersion = JSON.parse(open(`${root}/pkg/assistanthelp/catalog.json`)).version;
const endpoints = {
  scoring: [__ENV.K6_SCORING_ADDR || 'scoring:50051', 'proto/scoring/scoring.proto'],
  bureau: [__ENV.K6_BUREAU_ADDR || 'bureau-mocks:50053', 'proto/bureau/bureau.proto'],
  assistant: [__ENV.K6_ASSISTANT_ADDR || 'assistant:50052', 'proto/assistant/assistant.proto', 'proto/assistant/help.proto'],
};

const elapsed = new Trend('dependency_rpc_ms', true);
const journeys = new Counter('dependency_journeys');
const assistantResponses = {
  model: new Counter('assistant_model_responses'),
  fallback: new Counter('assistant_fallback_responses'),
  unknown: new Counter('assistant_unknown_responses'),
};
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

function textSource(response) {
  if (response.modelVersion === 'template') return 'fallback';
  return response.modelVersion ? 'model' : 'unknown';
}

function helpSource(response) {
  if (response.source === 'RESPONSE_SOURCE_TEMPLATE') return 'fallback';
  if (response.source === 'RESPONSE_SOURCE_MODEL' && response.modelVersion) return 'model';
  return 'unknown';
}

function assistant(iteration) {
  const fixture = assistantFixtures[iteration % assistantFixtures.length];
  const service = 'smartcredit.assistant.AssistantService';
  const summary = invoke('assistant', `${service}/SummarizeCase`, fixture.summary, response => !!response.text);
  const decision = assistantFixtures.find(item => item.explanation);
  const explanation = invoke('assistant', `${service}/ExplainDecision`, fixture.explanation || decision.explanation,
    response => !!response.text);

  const now = Date.now();
  const context = {
    ...helpFixture.context, catalog_version: catalogVersion,
    generated_at: new Date(now - 3000).toISOString(),
    valid_until: new Date(now + 55000).toISOString(),
  };
  const help = invoke('assistant', 'smartcredit.assistant.v2.AssistantHelpService/Help',
    { ...helpFixture, context }, response => response.catalogVersion === catalogVersion && response.blocks?.length > 0);

  const sources = {
    SummarizeCase: textSource(summary),
    ExplainDecision: textSource(explanation),
    Help: helpSource(help),
  };
  for (const [method, source] of Object.entries(sources)) {
    assistantResponses[source].add(1, { rpc: method });
  }
  if (assistantMode !== 'any' && !check(sources, {
    [`SummarizeCase used ${assistantMode}`]: value => value.SummarizeCase === assistantMode,
    [`ExplainDecision used ${assistantMode}`]: value => value.ExplainDecision === assistantMode,
    [`Help used ${assistantMode}`]: value => value.Help === assistantMode,
  })) {
    throw new Error(`Expected assistant responses from ${assistantMode}, got ${JSON.stringify(sources)}; Help fallback reason: ${help.fallbackReason || 'unspecified'}`);
  }
}

export default function () {
  const iteration = exec.scenario.iterationInTest;
  recordJourney(target, journeys, () => {
    if (clients.scoring) scoring(iteration);
    if (clients.bureau) bureau();
    if (clients.assistant) assistant(iteration);
  });
  sleep(pause);
}
