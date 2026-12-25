<template>
  <div class="terminals">
    <div class="terminal">
      <p>Your computer</p>
      <pre><b>$</b> silksend send photo.jpg
ready: silksend get <i>jnqxx3qofcz5…</i></pre>
    </div>
    <div class="terminal">
      <p>A friend's computer</p>
      <pre><b>$</b> silksend get <i>jnqxx3qofcz5…</i> photo.jpg
received 4200000 bytes (direct: true)</pre>
    </div>
  </div>
</template>

<style scoped>
.terminals { display: grid; gap: 16px; width: 100%; text-align: left; }
.terminal { border: 1px solid var(--vp-c-divider); border-radius: 12px; background: var(--vp-c-bg-soft); overflow: hidden; }
.terminal:last-child { border-color: var(--vp-c-brand-1); }
p { margin: 0; padding: 8px 16px; border-bottom: 1px solid var(--vp-c-divider); font-size: 13px; font-weight: 500; color: var(--vp-c-text-2); }
pre { margin: 0; padding: 14px 16px; overflow-x: auto; font-family: var(--vp-font-family-mono); font-size: 13px; line-height: 1.8; color: var(--vp-c-text-1); }
b { color: var(--vp-c-text-3); font-weight: 400; }
i { color: var(--vp-c-brand-1); font-style: normal; }
</style>
