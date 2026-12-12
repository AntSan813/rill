import assert from "node:assert/strict";
import { test, type TestContext } from "node:test";
import { composeAbortSignals } from "../../src/lib/abort-signals.ts";

function fallback(t: TestContext) {
  const descriptor = Object.getOwnPropertyDescriptor(AbortSignal, "any")!;
  Object.defineProperty(AbortSignal, "any", { configurable: true, value: undefined });
  t.after(() => Object.defineProperty(AbortSignal, "any", descriptor));
}

function observedSignal() {
  const controller = new AbortController(), active = new Set<EventListenerOrEventListenerObject>();
  const signal = controller.signal, add = signal.addEventListener.bind(signal), remove = signal.removeEventListener.bind(signal);
  Object.defineProperty(signal, "addEventListener", { value: (type: string, listener: EventListenerOrEventListenerObject, options?: AddEventListenerOptions | boolean) => {
    if (type === "abort") active.add(listener);
    add(type, listener, options);
  } });
  Object.defineProperty(signal, "removeEventListener", { value: (type: string, listener: EventListenerOrEventListenerObject, options?: EventListenerOptions | boolean) => {
    if (type === "abort") active.delete(listener);
    remove(type, listener, options);
  } });
  return { controller, signal, active };
}

test("available native signal composition remains authoritative", t => {
  const native = AbortSignal.any, descriptor = Object.getOwnPropertyDescriptor(AbortSignal, "any")!;
  const account = new AbortController(), caller = new AbortController();
  let calls = 0;
  Object.defineProperty(AbortSignal, "any", { configurable: true, value: (signals: AbortSignal[]) => {
    calls++; assert.deepEqual(signals, [account.signal, caller.signal]); return native(signals);
  } });
  t.after(() => Object.defineProperty(AbortSignal, "any", descriptor));
  const { signal: combined, dispose } = composeAbortSignals([account.signal, caller.signal]);
  assert.equal(calls, 1); assert.equal(combined.aborted, false);
  account.abort("Account changed");
  assert.equal(combined.aborted, true); assert.equal(combined.reason, "Account changed");
  dispose();
});

for (const parent of [0, 1]) test(`fallback forwards parent ${parent}'s abort and removes every parent listener`, t => {
  fallback(t);
  const parents = [observedSignal(), observedSignal()];
  const { signal: combined, dispose } = composeAbortSignals(parents.map(parent => parent.signal));
  assert.equal(combined.aborted, false);
  assert.ok(parents.every(parent => parent.active.size === 1));
  parents[parent].controller.abort("First cancellation");
  assert.equal(combined.aborted, true); assert.equal(combined.reason, "First cancellation");
  assert.ok(parents.every(parent => parent.active.size === 0));
  parents[1 - parent].controller.abort("Later cancellation");
  assert.equal(combined.reason, "First cancellation");
  dispose();
});

for (const parent of [0, 1]) test(`fallback handles already-aborted parent ${parent} without retaining listeners`, t => {
  fallback(t);
  const parents = [observedSignal(), observedSignal()];
  parents[parent].controller.abort("Already canceled");
  const { signal: combined, dispose } = composeAbortSignals(parents.map(parent => parent.signal));
  assert.equal(combined.aborted, true); assert.equal(combined.reason, "Already canceled");
  assert.ok(parents.every(parent => parent.active.size === 0));
  dispose();
});

test("completed fallback requests release parent listeners during a long station visit", t => {
  fallback(t);
  const parents = [observedSignal(), observedSignal()];
  for (let poll = 0; poll < 240; poll++) {
    const composition = composeAbortSignals(parents.map(parent => parent.signal));
    assert.ok(parents.every(parent => parent.active.size === 1));
    composition.dispose();
    composition.dispose(); // Completion and cancellation may both clean up.
    assert.ok(parents.every(parent => parent.active.size === 0));
  }
  assert.ok(parents.every(parent => !parent.signal.aborted));
});
