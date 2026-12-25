<template>
  <figure class="diagram">
    <svg viewBox="0 0 640 300" role="img" aria-labelledby="diagram-title diagram-desc">
      <title id="diagram-title">How two peers connect</title>
      <desc id="diagram-desc">
        1: the listener publishes its relay to the DHT and pkarr. 2: the dialer looks it up there.
        3: they connect through the relay. 4: the connection moves to a direct path between them.
      </desc>
      <defs>
        <marker id="arrow" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
          <path d="M0 0 8 4 0 8z" class="head" />
        </marker>
        <marker id="arrow-main" viewBox="0 0 8 8" refX="7" refY="4" markerWidth="5" markerHeight="5" orient="auto-start-reverse">
          <path d="M0 0 8 4 0 8z" class="head-main" />
        </marker>
      </defs>

      <path d="M130 116 226 50" class="line" marker-end="url(#arrow)" />
      <path d="M510 116 414 50" class="line" marker-end="url(#arrow)" />
      <path d="M150 150H226" class="line" marker-start="url(#arrow)" marker-end="url(#arrow)" />
      <path d="M490 150H414" class="line" marker-start="url(#arrow)" marker-end="url(#arrow)" />
      <path d="M80 186V250H560V186" class="line-main" marker-start="url(#arrow-main)" marker-end="url(#arrow-main)" />

      <g class="box">
        <rect x="230" y="14" width="180" height="56" rx="8" />
        <rect x="230" y="122" width="180" height="56" rx="8" />
        <rect x="14" y="118" width="132" height="64" rx="8" />
        <rect x="494" y="118" width="132" height="64" rx="8" />
      </g>
      <g class="name">
        <text x="320" y="47">DHT and pkarr</text>
        <text x="320" y="155">Relay</text>
        <text x="80" y="155">Listener</text>
        <text x="560" y="155">Dialer</text>
      </g>
      <g class="label">
        <text x="112" y="78">1. publish</text>
        <text x="528" y="78">2. look up</text>
        <text x="320" y="202">3. connect</text>
        <text x="320" y="276">4. direct path, when the routers allow it</text>
      </g>
    </svg>
  </figure>
</template>

<style scoped>
.diagram { margin: 24px 0; overflow-x: auto; }
svg { display: block; width: 100%; max-width: 640px; margin: 0 auto; }
.box rect { fill: var(--vp-c-bg-soft); stroke: var(--vp-c-border); }
.name text { fill: var(--vp-c-text-1); font-size: 16px; font-weight: 600; text-anchor: middle; }
.label text { fill: var(--vp-c-text-2); font-size: 14px; text-anchor: middle; }
.line { fill: none; stroke: var(--vp-c-text-3); stroke-width: 1.5; }
.line-main { fill: none; stroke: var(--vp-c-brand-1); stroke-width: 2.5; }
.head { fill: var(--vp-c-text-3); }
.head-main { fill: var(--vp-c-brand-1); }

/* The drawing shrinks on phones, so its text has to grow. */
@media (max-width: 639px) {
  .name text { font-size: 23px; }
  .label text { font-size: 21px; }
}
</style>
