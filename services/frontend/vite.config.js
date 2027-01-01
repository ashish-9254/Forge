import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'

// The proxy keeps the page and API on one origin, so the refresh cookie works.
export default defineConfig({
  plugins: [react()],
  server: { port: 5173, proxy: { '/api': 'http://localhost:8080', '/ws': { target: 'ws://localhost:8081', ws: true } } },
})
