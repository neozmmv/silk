import DefaultTheme from 'vitepress/theme'
import type { Theme } from 'vitepress'
import ConnectionDiagram from './ConnectionDiagram.vue'
import './style.css'

export default {
  extends: DefaultTheme,
  enhanceApp({ app }) {
    app.component('ConnectionDiagram', ConnectionDiagram)
  },
} satisfies Theme
