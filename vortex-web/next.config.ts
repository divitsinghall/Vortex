import type { NextConfig } from "next";

const nextConfig: NextConfig = {
  // The Docker image copies only the standalone output
  output: "standalone",
  // Stops next dev from adding an AGENTS.md file to the repo
  agentRules: false,
};

export default nextConfig;
