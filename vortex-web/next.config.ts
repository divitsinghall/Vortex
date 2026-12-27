import type { NextConfig } from "next";

const nextConfig: NextConfig = {
  // The Docker image copies only the standalone output
  output: "standalone",
};

export default nextConfig;
