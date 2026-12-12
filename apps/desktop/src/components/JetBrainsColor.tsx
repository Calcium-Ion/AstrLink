import { forwardRef, type SVGProps } from "react";

// The bundled icon library has no JetBrains mark.
export const JetBrainsColor = forwardRef<
  SVGSVGElement,
  SVGProps<SVGSVGElement> & { size?: number | string }
>(function JetBrainsColor({ size = "1em", style, ...props }, ref) {
  return (
    <svg
      height={size}
      ref={ref}
      style={{ flex: "none", lineHeight: 1, ...style }}
      viewBox="0 0 24 24"
      width={size}
      xmlns="http://www.w3.org/2000/svg"
      {...props}
    >
      <title>JetBrains</title>
      <rect fill="#000" height="24" rx="2" width="24" />
      <path
        d="M5.5 5h3.2v6.3c0 2-1.1 3.2-3.2 3.2H4v-2.2h1.2c.3 0 .5-.2.5-.6V7.2h-.2V5Zm5 0h4.3c1.8 0 2.9.9 2.9 2.3 0 .9-.5 1.6-1.3 1.9 1 .3 1.6 1.1 1.6 2.1 0 1.6-1.2 2.6-3.1 2.6h-4.4V5Zm2.6 2v1.9h1.4c.6 0 1-.4 1-1s-.4-.9-1-.9h-1.4Zm0 3.8v2h1.6c.7 0 1.1-.4 1.1-1s-.4-1-1.1-1h-1.6Z"
        fill="#fff"
      />
      <path d="M4 18h9v2H4v-2Z" fill="#fff" />
    </svg>
  );
});
