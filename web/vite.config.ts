import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import path from "path";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: {
      "@": path.resolve(__dirname, "./src"),
    },
  },
  build: {
    rollupOptions: {
      output: {
        // Keep public portal lightweight and isolated from admin-only libraries (charts/forms/etc.).
        manualChunks(id) {
          if (id.includes("node_modules/recharts")) return "admin-charts";
          if (id.includes("node_modules/react-hook-form") || id.includes("node_modules/zod")) return "admin-forms";
          if (id.includes("node_modules/qrcode.react")) return "portal-qr";
        },
      },
    },
  },
  server: {
    port: 5173,
    proxy: {
      "/api": "http://localhost:8080",
      "/sub": "http://localhost:8080",
    },
  },
});
