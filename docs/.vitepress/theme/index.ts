import DefaultTheme from 'vitepress/theme'
import type { Theme } from 'vitepress'
import ConnectionDiagram from './ConnectionDiagram.vue'
import Layout from './Layout.vue'
import './style.css'

export default {
  extends: DefaultTheme,
  Layout,
  enhanceApp({ app }) {
    app.component('ConnectionDiagram', ConnectionDiagram)
  },
} satisfies Theme
