import { check, sleep } from 'k6';
import exec from 'k6/execution';
import { Counter, Gauge, Trend } from 'k6/metrics';
import { Connection, Consumer, FIRST_OFFSET, SCHEMA_TYPE_STRING, SchemaRegistry, Writer } from 'k6/x/kafka';

const brokers = (__ENV.KAFKA_BROKERS || 'kafka:19092').split(',');
const topic = __ENV.KAFKA_TOPIC || '';
const vus = Number(__ENV.KAFKA_VUS || 2);
const batches = Number(__ENV.KAFKA_BATCHES || 20);
const batchSize = Number(__ENV.KAFKA_BATCH_SIZE || 50);
const partitions = Number(__ENV.KAFKA_PARTITIONS || 3);
const payloadBytes = Number(__ENV.KAFKA_PAYLOAD_BYTES || 512);
const batchPause = Number(__ENV.KAFKA_BATCH_PAUSE || 0.1);
const expected = vus * batches * batchSize;

if (!/^smart-credit-q1-[0-9a-f]{16}$/.test(topic)) {
  throw new Error('Use a fresh topic with the smart-credit-q1-<16 hex digits> name.');
}
if (![vus, batches, batchSize, partitions, payloadBytes].every(n => Number.isSafeInteger(n) && n > 0) ||
    !Number.isFinite(batchPause) || batchPause < 0 || !Number.isSafeInteger(expected) || expected > 1000000 ||
    payloadBytes > 65536) {
  throw new Error('Use positive integers, at most 1M messages and a payload of at most 64 KiB.');
}

const produced = new Counter('broker_messages_written');
const consumed = new Counter('broker_messages_read');
const writeTime = new Trend('broker_write_batch_ms', true);
const readTime = new Trend('broker_read_batch_ms', true);
const writeRate = new Gauge('broker_write_phase_messages_per_second');
const readRate = new Gauge('broker_read_phase_messages_per_second');
const schema = new SchemaRegistry();
const keySchema = SCHEMA_TYPE_STRING;
const payload = schema.serialize({ data: 'x'.repeat(payloadBytes), schemaType: SCHEMA_TYPE_STRING });
const writer = new Writer({
  brokers, topic, requiredAcks: -1, batchTimeout: 10, maxAttempts: 3, autoCreateTopic: false,
});

export const options = {
  scenarios: {
    write: { executor: 'per-vu-iterations', vus, iterations: batches, maxDuration: '10m' },
  },
  teardownTimeout: '2m',
  thresholds: {
    broker_messages_written: [`count==${expected}`],
    broker_messages_read: [`count==${expected}`],
    kafka_writer_error_count: ['count==0'],
    kafka_reader_error_count: ['count==0'],
    checks: ['rate==1'],
  },
};

export function setup() {
  const admin = new Connection({ address: brokers[0] });
  try {
    if (admin.listTopics().includes(topic)) {
      throw new Error(`Kafka test topic already exists: ${topic}`);
    }
    admin.createTopic({
      topic, numPartitions: partitions, replicationFactor: 1,
      configEntries: [{ configName: 'retention.ms', configValue: '3600000' }],
    });
    console.log(`Kafka broker test topic: ${topic}`);
  } finally {
    admin.close();
  }
  sleep(2);
  return { started: Date.now() };
}

export default function () {
  const iteration = exec.scenario.iterationInTest;
  const messages = Array.from({ length: batchSize }, (_, index) => ({
    key: schema.serialize({ data: `${iteration}/${index}`, schemaType: keySchema }),
    value: payload,
  }));
  const started = Date.now();
  writer.produce({ messages });
  writeTime.add(Date.now() - started);
  produced.add(messages.length);
  sleep(batchPause);
}

export function teardown(run) {
  const writeDuration = Math.max(Date.now() - run.started, 1);
  const consumer = new Consumer({ brokers, topic, groupId: topic, startOffset: FIRST_OFFSET, maxWait: '2s' });
  const admin = new Connection({ address: brokers[0] });
  try {
    const readingStarted = Date.now();
    const deadline = readingStarted + 75000;
    const keys = new Set();
    let count = 0;
    let valid = true;
    while (Date.now() < deadline && count < expected) {
      const started = Date.now();
      const messages = consumer.consume({ maxMessages: Math.min(500, expected - count), expectTimeout: true });
      if (!messages.length) continue;
      readTime.add(Date.now() - started);
      for (const message of messages) {
        const key = schema.deserialize({ data: message.key, schemaType: keySchema });
        const match = /^(\d+)\/(\d+)$/.exec(String(key));
        valid = valid && !!match && Number(match[1]) < vus * batches && Number(match[2]) < batchSize;
        keys.add(key);
      }
      count += messages.length;
      consumed.add(messages.length);
    }
    const readDuration = Math.max(Date.now() - readingStarted, 1);
    const extraMessages = count === expected
      ? consumer.consume({ maxMessages: 1, expectTimeout: true }) : [];
    consumer.commitOffsets();
    readRate.add(count * 1000 / readDuration);
    check(count, {
      'consumer received every produced message': received => received === expected,
      'consumer received unique test keys': received => valid && keys.size === received,
      'consumer found no extra messages': () => extraMessages.length === 0,
    });
    if (count !== expected || !valid || keys.size !== count || extraMessages.length) {
      throw new Error(`Unexpected Kafka messages: expected ${expected}, received ${count}, unique ${keys.size}, extra ${extraMessages.length}`);
    }
    writeRate.add(count * 1000 / writeDuration);
    sleep(20);
  } finally {
    try {
      consumer.close();
    } finally {
      try {
        admin.deleteTopic(topic);
      } finally {
        admin.close();
      }
    }
  }
}
