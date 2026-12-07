import { defineConfig } from "vite"
import react from "@vitejs/plugin-react"
import tailwindcss from "@tailwindcss/vite"

export default defineConfig({
  input: "app/app.tsx",
  plugins: [react(), tailwindcss()],
  server: {
    cors: { origin: "http://localhost:8000" },
  },
  build: {
    manifest: true,
  },
})
