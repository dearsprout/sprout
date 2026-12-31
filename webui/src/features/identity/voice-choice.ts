import type { VoiceCatalog } from "@/client/api";

export function canChooseVoice(catalog?: VoiceCatalog): catalog is VoiceCatalog {
  return catalog?.status === "available" && catalog.voices.length > 1;
}
