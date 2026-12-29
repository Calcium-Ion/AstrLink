import { forwardRef, type SVGProps } from "react";

import astrlinkLogo from "@/assets/astrlink-logo.svg";

export const AstrLinkColor = forwardRef<
  SVGSVGElement,
  SVGProps<SVGSVGElement> & { size?: number | string }
>(function AstrLinkColor({ size = "1em", style, ...props }, ref) {
  return (
    <svg
      height={size}
      ref={ref}
      style={{ flex: "none", lineHeight: 1, ...style }}
      viewBox="0 0 512 512"
      width={size}
      xmlns="http://www.w3.org/2000/svg"
      {...props}
    >
      <title>AstrLink</title>
      <image height="512" href={astrlinkLogo} width="512" />
    </svg>
  );
});
