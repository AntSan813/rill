import type { BrowserContext, Page } from "@playwright/test";

export type RecordingSourcesProbe = Window & {
  recordingSources: Record<string, string>;
  cueDurations: Record<string, number>;
  /** The server recording behind a media source, or the source itself. */
  recordingSource: (src: string) => string;
  recordingSourcesInstalled?: boolean;
};

/** Keep fetched recording identity visible to media probes after buffering.
 * Locally synthesized cue blobs deliberately have no recording identity. */
export async function installRecordingSources(target: Page | BrowserContext) {
  await target.addInitScript(() => {
    const probe = window as RecordingSourcesProbe;
    if (probe.recordingSourcesInstalled) return;
    probe.recordingSourcesInstalled = true;
    probe.recordingSources = Object.create(null) as Record<string, string>;
    probe.cueDurations = Object.create(null) as Record<string, number>;
    probe.recordingSource = src => probe.recordingSources[src] || src;
    const sources = new WeakMap<Blob, string>();
    const blob = Response.prototype.blob;
    Response.prototype.blob = function() {
      const source = this.url;
      return blob.call(this).then(value => {
        if (/\/v1\/(?:segments\/[^/]+\/audio|sponsor-spots\/[^/]+\/audio|public\/stations\/[^/]+\/segments\/[^/]+\/audio|channels\/[^/]+\/transitions\/)/.test(source)) sources.set(value, source);
        return value;
      });
    };
    const createObjectURL = URL.createObjectURL;
    URL.createObjectURL = function(value) {
      const url = createObjectURL.call(this, value);
      const source = value instanceof Blob ? sources.get(value) : undefined;
      if (source) probe.recordingSources[url] = source;
      else if (value instanceof Blob && value.type === "audio/wav") void value.arrayBuffer().then(buffer => {
        const wave = new DataView(buffer);
        probe.cueDurations[url] = wave.getUint32(40, true) / wave.getUint32(28, true);
      });
      return url;
    };
  });
}
