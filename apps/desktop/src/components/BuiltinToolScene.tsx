import { searchPreset, type BuiltinToolKind } from "@/builtin-tools-model";
import { ExternalToolIcon } from "./ExternalToolIcon";
import { ServiceKindIcon } from "./ServiceKindIcon";
import type { RoutableService } from "@/service-model";

// A small sky chart for the dialog header. The search lens follows the
// provider selected below, including an existing gateway provider.
export function BuiltinToolScene({
  kind,
  base,
  provider,
}: {
  kind: BuiltinToolKind;
  base?: string;
  provider?: RoutableService;
}) {
  const search = kind === "web_search";
  return (
    <div
      aria-hidden="true"
      className="pointer-events-none absolute right-9 top-1/2 h-[88px] w-48 -translate-y-1/2 select-none max-[510px]:origin-right max-[510px]:right-8 max-[510px]:scale-75 max-[370px]:hidden"
    >
      <svg
        viewBox="0 0 192 88"
        className="size-full text-primary"
        fill="none"
        strokeLinecap="round"
        strokeLinejoin="round"
      >
        <path
          d="M6 59 30 43 54 49 67 24M132 18l25 14 23-11"
          stroke="currentColor"
          opacity=".19"
          strokeDasharray="2 4"
        />
        <g fill="currentColor" opacity=".38">
          <circle cx="6" cy="59" r="1.5" />
          <circle cx="30" cy="43" r="2" />
          <circle cx="54" cy="49" r="1.25" />
          <circle cx="67" cy="24" r="1.5" />
          <circle cx="157" cy="32" r="1.5" />
          <circle cx="180" cy="21" r="1.25" />
        </g>
        <path
          d="M46 14q1 7 7 7-6 1-7 7-1-6-7-7 6-1 7-7Zm122 30q.5 5 5 5-4.5 1-5 5-1-4-5-5 4-1 5-5Z"
          fill="var(--sky-series-4)"
        />
        <path
          d="M144 8q1 6 6 6-5 1-6 6-1-5-6-6 5 0 6-6ZM49 62q1 4 5 5-4 0-5 5-1-5-5-5 4-1 5-5Z"
          fill="var(--tide)"
        />
        {search ? (
          <>
            <g
              transform="rotate(19 96 43)"
              stroke="var(--sky-series-1)"
              strokeWidth="1.3"
            >
              <circle
                cx="96"
                cy="43"
                r="32"
                fill="var(--sky-series-1)"
                fillOpacity=".18"
              />
              <ellipse cx="96" cy="43" rx="16" ry="32" />
              <path d="M96 11v64M64 43h64M69 26q27 10 54 0M69 60q27-10 54 0" />
              <path d="M78 22q-6 5-8 14" stroke="var(--card)" strokeWidth="3" />
            </g>
            <path
              d="M64 45C21 81 96 67 128 42S156 14 119 21"
              stroke="var(--sky-series-1)"
              strokeWidth="1.4"
            />
            <circle
              cx="66"
              cy="63"
              r="4"
              fill="var(--sky-sun)"
              stroke="var(--series-2)"
              strokeWidth="1.4"
            />
            <path d="m138 59 14 14" stroke="currentColor" strokeWidth="9" />
            <path
              d="m143 64 9 9"
              stroke="var(--sky-sun-edge)"
              strokeWidth="5.5"
            />
            <circle
              cx="126"
              cy="46"
              r="19"
              fill="var(--card)"
              stroke="currentColor"
              strokeWidth="4"
            />
            <path
              d="M110 44q1-9 9-12"
              stroke="var(--sky-series-1)"
              opacity=".6"
              strokeWidth="1.5"
            />
          </>
        ) : (
          <>
            <g transform="rotate(-13 100 44)">
              <rect
                x="64"
                y="16"
                width="65"
                height="50"
                rx="6"
                fill="var(--sky-sun)"
                stroke="var(--sky-sun-edge)"
                strokeWidth="2"
              />
            </g>
            <g transform="rotate(9 108 46)" strokeWidth="1.8">
              <rect
                x="75"
                y="21"
                width="65"
                height="51"
                rx="6"
                fill="var(--card)"
                stroke="currentColor"
              />
              <rect
                x="81"
                y="27"
                width="53"
                height="35"
                rx="3"
                fill="var(--tide-wash)"
              />
              <circle cx="119" cy="37" r="5.5" fill="var(--sky-series-4)" />
              <path
                d="m81 56 16-17a3 3 0 0 1 4 0l24 23H84q-3 0-3-3"
                fill="var(--sky-series-1)"
              />
              <path
                d="m100 62 16-15q2-2 4 0l14 10v2q0 3-3 3"
                fill="var(--sky-series-3)"
              />
              <path d="m95 67 20 0" stroke="var(--border)" />
            </g>
            <path
              d="M140 27q1 11 10 11-9 1-10 11-2-10-11-11 9-1 11-11Z"
              fill="var(--sky-sun)"
              stroke="var(--series-4)"
              strokeWidth="1.4"
            />
          </>
        )}
      </svg>
      {search ? (
        <span
          key={provider?.id ?? searchPreset(base)?.id ?? "custom"}
          className="absolute left-[114px] top-[34px] grid size-6 place-items-center motion-safe:animate-in motion-safe:zoom-in-75 motion-safe:duration-200"
        >
          {provider ? (
            <ServiceKindIcon kind={provider.kind} size={19} />
          ) : (
            <ExternalToolIcon kind={kind} base={base} size={19} />
          )}
        </span>
      ) : null}
    </div>
  );
}
