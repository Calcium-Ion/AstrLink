// Adapted from https://lucide-animated.com/r/smile.json; MIT, (c) 2024-2026 pqoqubbw.
// See LICENSE and README.md in this directory.
import type { Variants } from "motion/react";
import { motion } from "motion/react";
import { createAnimatedIcon } from "./create-animated-icon";

const MOUTH_VARIANTS: Variants = {
  normal: {
    d: "M8 14s1.5 2 4 2 4-2 4-2",
    transition: { duration: 0.2, ease: "easeOut" },
  },
  animate: {
    d: "M7.5 13.5s1.8 3.5 4.5 3.5 4.5-3.5 4.5-3.5",
    transition: { duration: 0.28, ease: "easeOut" },
  },
};

const EYE_VARIANTS: Variants = {
  normal: {
    d: "M14.9 9Q15 9 15.1 9",
    transition: { duration: 0.16, ease: "easeOut" },
  },
  animate: {
    d: "M13.5 9.5Q15 7.5 16.5 9.5",
    transition: { duration: 0.2, ease: "easeOut" },
  },
};

export const Smile = createAnimatedIcon("smile", (controls) => (
  <>
    {/* Keep the entire outline inside the viewBox, including on focus. */}
    <circle cx="12" cy="12" r="10" />
    <motion.path
      animate={controls}
      d="M8 14s1.5 2 4 2 4-2 4-2"
      initial="normal"
      variants={MOUTH_VARIANTS}
    />
    <path d="M8.9 9h.2" />
    <motion.path
      animate={controls}
      d="M14.9 9Q15 9 15.1 9"
      initial="normal"
      variants={EYE_VARIANTS}
    />
  </>
));
