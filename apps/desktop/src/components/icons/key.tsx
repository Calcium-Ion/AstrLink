// Adapted from https://lucide-animated.com/r/key.json; MIT, (c) 2024-2026 pqoqubbw.
// See LICENSE and README.md in this directory.
import { motion } from "motion/react";
import { createAnimatedIcon } from "./create-animated-icon";

export const Key = createAnimatedIcon("key", (controls) => (
  <motion.g
    animate={controls}
    initial="normal"
    style={{ transformOrigin: "12px 12px" }}
    variants={{
      normal: {
        rotate: 0,
        scale: 1,
        y: 0,
        transition: { duration: 0.2, ease: "easeOut" },
      },
      animate: {
        // Keep the tip and ring inside the 24-unit canvas as the key turns.
        rotate: [0, -12, -5, -8],
        scale: [1, 0.9, 0.96, 0.93],
        y: [0, 1, 0.45, 0.7],
        transition: {
          duration: 0.5,
          times: [0, 0.45, 0.75, 1],
          ease: "easeInOut",
        },
      },
    }}
  >
    <path d="m15.5 7.5 2.3 2.3a1 1 0 0 0 1.4 0l2.1-2.1a1 1 0 0 0 0-1.4L19 4" />
    <path d="m21 2-9.6 9.6" />
    <circle cx="7.5" cy="15.5" r="5.5" />
  </motion.g>
));
