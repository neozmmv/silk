import { defineConfig } from 'vitepress'

const repo = 'https://github.com/neozmmv/silk'
const reference = 'https://pkg.go.dev/github.com/neozmmv/silk'

export default defineConfig({
  title: 'silk',
  description: 'Connect Go programs by public key, directly or through a relay.',
  // "/silk/" on github.io, "/" on a domain of its own. The workflow sets it.
  base: process.env.DOCS_BASE || '/',
  cleanUrls: true,
  head: [['meta', { name: 'author', content: 'neozmmv' }]],
  markdown: {
    // Hide the comments that mark which part of a program a page shows.
    codeTransformers: [
      {
        preprocess: (code) => code.replace(/^[ \t]*\/\/ #(end)?region.*\n?/gm, ''),
      },
    ],
  },
  themeConfig: {
    nav: [
      { text: 'Docs', link: '/getting-started', activeMatch: '^/(?!$)' },
      { text: 'API reference', link: reference },
    ],
    sidebar: [
      {
        text: 'Use silk',
        items: [
          { text: 'Getting started', link: '/getting-started' },
          { text: 'How it works', link: '/how-it-works' },
          { text: 'Guides', link: '/guides' },
          { text: 'Presets and options', link: '/presets' },
        ],
      },
      {
        text: 'Run it for real',
        items: [
          { text: 'Host a relay', link: '/relay' },
          { text: 'Security and privacy', link: '/security' },
          { text: 'Troubleshooting', link: '/troubleshooting' },
        ],
      },
      {
        text: 'Under the hood',
        items: [
          { text: 'Technical description', link: '/technical' },
          { text: 'API reference', link: reference },
        ],
      },
    ],
    outline: [2, 3],
    search: { provider: 'local' },
    socialLinks: [{ icon: 'github', link: repo }],
    editLink: { pattern: `${repo}/edit/master/docs/:path`, text: 'Edit this page' },
    footer: {
      message: 'Released under the MIT and Apache 2.0 licenses.',
      copyright: 'Made by <a href="https://github.com/neozmmv">neozmmv</a>',
    },
  },
})
