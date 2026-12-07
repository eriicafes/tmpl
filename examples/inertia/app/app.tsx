import "vite/modulepreload-polyfill"
import { createInertiaApp } from "@inertiajs/react"
import { createRoot } from "react-dom/client"
import "./app.css"
import Layout from "./Layout"

createInertiaApp({
  resolve: (name) => {
    const pages = import.meta.glob("./pages/**/*.tsx", { eager: false })
    return (pages[`./pages/${name}.tsx`] as () => Promise<any>)()
  },
  layout: () => Layout,
  setup({ el, App, props }) {
    createRoot(el).render(<App {...props} />)
  },
})
