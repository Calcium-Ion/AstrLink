// Adapted from https://lucide-animated.com/r/route.json; MIT, (c) 2024-2026 pqoqubbw.
// See LICENSE and README.md in this directory.
import { motion, type Variants } from "motion/react";
import { createAnimatedIcon } from "./create-animated-icon";

// Pulse inside the endpoints so their joins with the route stay fixed.
const DOT_VARIANTS: Variants = {
  normal: {
    opacity: 0,
    transition: { duration: 0.12 },
  },
  animate: (delay: number) => ({
    opacity: [0, 1, 1, 0],
    transition: { duration: 0.4, delay, ease: "easeInOut" },
  }),
};

export const Route = createAnimatedIcon("route", (controls) => (
  <>
    <path
      strokeLinecap="butt"
      d="M9 19h8.5a3.5 3.5 0 0 0 0-7h-11a3.5 3.5 0 0 1 0-7H15"
    />
    {[
      [6, 19],
      [18, 5],
    ].map(([cx, cy], index) => (
      <g key={cx}>
        <circle cx={cx} cy={cy} r="3" />
        <motion.circle
          cx={cx}
          cy={cy}
          r="1.1"
          fill="currentColor"
          stroke="none"
          animate={controls}
          custom={index * 0.22}
          initial="normal"
          variants={DOT_VARIANTS}
        />
      </g>
    ))}
  </>
));
