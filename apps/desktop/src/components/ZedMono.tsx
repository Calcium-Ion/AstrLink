import { forwardRef, type SVGProps } from "react";

// The bundled icon library has no Zed mark.
export const ZedMono = forwardRef<
  SVGSVGElement,
  SVGProps<SVGSVGElement> & { size?: number | string }
>(function ZedMono({ size = "1em", style, ...props }, ref) {
  return (
    <svg
      fill="currentColor"
      height={size}
      ref={ref}
      style={{ flex: "none", lineHeight: 1, ...style }}
      viewBox="0 0 24 24"
      width={size}
      xmlns="http://www.w3.org/2000/svg"
      {...props}
    >
      <title>Zed</title>
      <path
        clipRule="evenodd"
        d="M2.5 1A1.5 1.5 0 0 0 1 2.5v19A1.5 1.5 0 0 0 2.5 23h19a1.5 1.5 0 0 0 1.5-1.5v-19A1.5 1.5 0 0 0 21.5 1h-19ZM3 3v18h18V3H3Z"
        fillRule="evenodd"
      />
      <path d="M6 6h12v2.2L9.4 15.8H18V18H6v-2.2l8.6-7.6H6V6Z" />
    </svg>
  );
});
