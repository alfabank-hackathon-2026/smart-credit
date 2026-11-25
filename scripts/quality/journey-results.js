import { Counter, Rate } from 'k6/metrics';

const attempts = new Counter('journey_attempts');
const success = new Rate('journey_success');
const unfinished = new Counter('unfinished_journeys');

export function journeyThresholds(kinds) {
  const thresholds = {
    journey_success: ['rate==1'],
    unfinished_journeys: ['count==0'],
    dropped_iterations: ['count==0'],
  };
  for (const kind of kinds) {
    thresholds[`journey_attempts{journey:${kind}}`] = ['count>0'];
    thresholds[`journey_success{journey:${kind}}`] = ['rate==1'];
    thresholds[`unfinished_journeys{journey:${kind}}`] = ['count==0'];
  }
  return thresholds;
}

export function recordJourney(kind, completed, run) {
  const tags = { journey: kind };
  // k6 can stop a VU without returning to JavaScript. Keep the balance of
  // started journeys and those that reported an outcome.
  unfinished.add(1, tags);
  attempts.add(1, tags);
  try {
    run();
    completed.add(1, tags);
    success.add(true, tags);
  } catch (error) {
    success.add(false, tags);
    throw error;
  } finally {
    unfinished.add(-1, tags);
  }
}
