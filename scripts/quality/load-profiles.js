export function loadProfile(name, vus) {
  const ramp = stages => ({ executor: 'ramping-vus', startVUs: 0, stages });
  const profiles = {
    smoke: { executor: 'per-vu-iterations', vus: 2, iterations: 1, maxDuration: '30s' },
    normal: { executor: 'constant-vus', vus, duration: __ENV.Q1_LOAD_DURATION || '5m' },
    step: ramp([
      { duration: '15s', target: Math.ceil(vus / 2) },
      { duration: '45s', target: Math.ceil(vus / 2) },
      { duration: '15s', target: vus },
      { duration: '1m45s', target: vus },
      { duration: '15s', target: vus * 2 },
      { duration: '1m45s', target: vus * 2 },
      { duration: '1m', target: 0 },
    ]),
    spike: ramp([
      { duration: '1m', target: Math.ceil(vus / 2) },
      { duration: '5s', target: vus * 2 },
      { duration: '30s', target: vus * 2 },
      { duration: '5s', target: Math.ceil(vus / 2) },
      { duration: '1m', target: 0 },
    ]),
    soak: { executor: 'constant-vus', vus, duration: '30m' },
  };
  if (!Object.prototype.hasOwnProperty.call(profiles, name)) {
    throw new Error('LOAD_PROFILE must be smoke, normal, step, spike or soak.');
  }
  return profiles[name];
}
