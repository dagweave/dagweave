import type { NextConfig } from "next";

// The browser talks to Next same-origin at /api; Next proxies to the Go API.
// This removes CORS and the build-time API base baking that the Vite app needed.
const nextConfig: NextConfig = {
  output: "standalone",
  reactStrictMode: true,
  async rewrites() {
    const base = process.env.API_INTERNAL_BASE ?? "http://localhost:8080";
    return [{ source: "/api/:path*", destination: `${base}/api/:path*` }];
  },
};

export default nextConfig;
