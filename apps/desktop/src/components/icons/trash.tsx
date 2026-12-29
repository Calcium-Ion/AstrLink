import { motion } from "motion/react";
import { createAnimatedIcon } from "./create-animated-icon";

export const Trash = createAnimatedIcon("trash", (controls) => (
  <>
    <motion.path
      d="M3.5 6h17M9 6V3h6v3"
      animate={controls}
      variants={{ normal: { y: 0 }, animate: { y: -1.5 } }}
      transition={{ duration: 0.15 }}
    />
    <path d="m5.5 6 1 13.5Q6.6 21 8 21h8q1.4 0 1.5-1.5L18.5 6M10 10v7m4-7v7" />
  </>
));
