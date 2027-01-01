import { QRCodeSVG } from "@rc-component/qrcode";

/** Encode locally, including the four-module quiet zone needed by scanners. */
export function QRCode({ label, value }: { label: string; value: string }) {
  return (
    <QRCodeSVG
      role="img"
      aria-label={label}
      level="M"
      marginSize={4}
      size={192}
      value={value}
    />
  );
}
