import type { Config } from "tailwindcss";

const config: Config = {
  content: ["./src/**/*.{ts,tsx}"],
  theme: {
    extend: {
      colors: {
        navy: { DEFAULT: "#0B1F3A", light: "#16355F" },
        gold: { DEFAULT: "#C9A227", soft: "#F6EBD0" },
      },
    },
  },
  plugins: [],
};

export default config;
