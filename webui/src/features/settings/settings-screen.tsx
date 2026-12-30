import { lazy, Suspense } from "react";
import type { SettingsProps } from "./settings";

const SettingsPages = lazy(() => import("./settings").then((module) => ({ default: module.SettingsPages })));

/** The settings, loaded when they are first opened. */
export function SettingsScreen(props: SettingsProps) {
  return <Suspense fallback={null}><SettingsPages {...props} /></Suspense>;
}
