import { nativeBridge } from "./runtime";

/** Presence for UI and browser previews, independent of command mocks. */
export function hasNativeHost(): boolean {
  return nativeBridge() !== undefined;
}
