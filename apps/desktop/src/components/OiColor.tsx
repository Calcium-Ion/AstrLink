import { forwardRef, type SVGProps } from "react";

// Official mark from https://github.com/egoist/oi (website/src/components/mark.tsx).
// Copyright (c) 2026 egoist. MIT licensed; see LICENSES/oi-MIT.txt.
export const OiColor = forwardRef<
  SVGSVGElement,
  SVGProps<SVGSVGElement> & { size?: string | number }
>(function OiColor({ size = "1em", style, ...props }, ref) {
  return (
    <svg
      ref={ref}
      height={size}
      width={size}
      viewBox="-8 50 158 158"
      fill="none"
      style={{ flex: "none", lineHeight: 1, ...style }}
      xmlns="http://www.w3.org/2000/svg"
      {...props}
    >
      <title>oi</title>
      <circle cx="50" cy="150" r="36" stroke="currentColor" strokeWidth="28" />
      <rect x="114" y="100" width="28" height="100" fill="currentColor" />
      <circle cx="128" cy="72" r="14" fill="#e8361e" />
    </svg>
  );
});
