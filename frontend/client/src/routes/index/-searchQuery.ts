/** Appliances the recipe search can be narrowed to. */
export type Appliance = "hotcook" | "recolte";

// Appliance recipes carry these words in their titles, so adding one to the
// search text narrows the results to that appliance.
const applianceKeywords: Record<Appliance, string> = {
  hotcook: "ホットクック",
  recolte: "レコルト",
};

/**
 * Returns the text to search for, given what the user typed and the appliance
 * they chose, if any.
 */
export function searchQuery(text: string, appliance: Appliance | null): string {
  const trimmed = text.trim();
  if (!appliance) {
    return trimmed;
  }
  const keyword = applianceKeywords[appliance];
  if (trimmed.includes(keyword)) {
    return trimmed;
  }
  return trimmed ? `${keyword} ${trimmed}` : keyword;
}
