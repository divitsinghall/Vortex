import type { NextConfig } from "next";

const nextConfig: NextConfig = {
  // The Docker image copies only the standalone output
  output: "standalone",

  // Proxied so the browser stays on one origin. The target is fixed at build time.
  async rewrites() {
    const apiUrl = process.env.NEXT_PUBLIC_API_URL || "http://localhost:8080";
    return [
      {
        source: "/api/:path*",
        destination: `${apiUrl}/:path*`,
      },
    ];
  },
};

export default nextConfig;
