// Adapted from https://lucide-animated.com/; MIT, (c) 2024-2026 pqoqubbw.
// See LICENSE and README.md in this directory.
import type { Variants } from "motion/react";
import { motion } from "motion/react";
import { createAnimatedIcon } from "./create-animated-icon";

const UP_VARIANTS: Variants = {
  normal: { translateY: 0 },
  animate: {
    translateY: [0, -2, 0],
    transition: {
      duration: 0.35,
    },
  },
};

const DOWN_VARIANTS: Variants = {
  normal: { translateY: 0 },
  animate: {
    translateY: [0, 2, 0],
    transition: {
      duration: 0.35,
    },
  },
};

export const ArrowUpDown = createAnimatedIcon("arrow-up-down", (controls) => (
  <>
    <motion.path
      animate={controls}
      d="m21 16-4 4-4-4"
      variants={DOWN_VARIANTS}
    />
    <motion.path animate={controls} d="M17 20V4" variants={DOWN_VARIANTS} />
    <motion.path animate={controls} d="m3 8 4-4 4 4" variants={UP_VARIANTS} />
    <motion.path animate={controls} d="M7 4v16" variants={UP_VARIANTS} />
  </>
));
