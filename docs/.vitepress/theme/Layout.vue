<script setup lang="ts">
import DefaultTheme from 'vitepress/theme'
import Terminals from './Terminals.vue'

const { Layout } = DefaultTheme
</script>

<template>
  <Layout>
    <template #home-hero-image><Terminals /></template>
    <template #doc-after>
      <p class="credit">
        silk is made by <a href="https://github.com/neozmmv">neozmmv</a>, and is open source.
      </p>
    </template>
  </Layout>
</template>

<style scoped>
.credit { margin: 32px 0 0; font-size: 14px; color: var(--vp-c-text-2); }
.credit a { color: var(--vp-c-brand-1); font-weight: 500; }
</style>
