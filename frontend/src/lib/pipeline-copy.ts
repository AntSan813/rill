/** Translate Rill's saved explanations, without exposing diagnostic identifiers. */
export function pipelineExplanation(value: string, fallback = "Reporting updated."): string {
  const known: Record<string, string> = {
    "First coverage on this station": "First conversation for this station.",
    "Unchanged reporting; reuse the substantive conversation": "The reporting is unchanged, so the saved conversation is reused.",
    "First report creates this story": "The first article started this story.",
    "Source metadata changed; the reported text is unchanged": "The article’s details changed; its reporting stayed the same.",
    "An existing source corrected or expanded its reported text": "An article was corrected or expanded.",
    "Another source corroborates the same reported text": "Another outlet confirmed the same reporting.",
    "A new source adds substantial text not present in the existing evidence": "A new article added reporting the story did not have before.",
    "Added evidence has too little novel text to qualify as a development": "More reporting was added without a new development.",
    "Topic rules or source connections changed": "The story’s topics changed after source or topic settings changed.",
  };
  if (known[value]) return known[value];
  const text = value
    .replace(/\bevidence r(\d+)(?:,? development \d+)?/gi, "Update $1")
    .replace(/\bqualifying development\b/gi, "New development")
    .replace(/\btopic classification changed\b/gi, "Topic changed")
    .replace(/\bevidence added or updated\b/gi, "More reporting added")
    .replace(/\bevidence revisions?\b/gi, "updates")
    .replace(/\bdevelopment version\b/gi, "update")
    .replace(/\bsource reports\b/gi, "articles")
    .replace(/\breports?\b/gi, match => match.toLowerCase() === "reports" ? "articles" : "article")
    .replace(/\bsegments?\b/gi, match => match.toLowerCase() === "segments" ? "conversations" : "conversation")
    .replace(/\bclassification\b/gi, "topic")
    .replace(/\bevidence\b/gi, "reporting")
    .replace(/\bnamed entities\b/gi, "people, places or organizations");
  // Saved diagnostics may contain hashes, enum values and resource IDs.
  return !text.trim() || /\br\d+\b|\bdevelopment \d+\b|\b\w+_\w+\b|\b(?:story|report|segment|show|source|topic)-[\w-]+\b|\b[\da-f]{16,}\b|\b(?:HTTP|RSS|SQL|API|URL)\b/i.test(text) ? fallback : text;
}

export function sourceFailure(error: string): string {
  if (/account_not_found/i.test(error)) return "the Bluesky account wasn't found";
  if (/account_unavailable/i.test(error)) return "the account limits who can see its posts";
  if (/rate_limited/i.test(error)) return "Bluesky asked Rill to slow down; it will try again shortly";
  if (/invalid_response/i.test(error)) return "Bluesky sent a response Rill couldn't read";
  if (/robots_disallowed/i.test(error)) return "the site asks automated readers not to visit this page";
  if (/robots_unavailable/i.test(error)) return "the site's robots.txt could not be read";
  if (/no_items_found/i.test(error)) return "no article links were found on the page";
  if (/not_html/i.test(error)) return "the address is not a web page";
  if (/no_feed_found/i.test(error)) return "no RSS or Atom feed was found at this address";
  if (/too_large/i.test(error)) return "the source is too large to read";
  if (/unreachable/i.test(error)) return "the source could not be reached";
  if (/404|not found/i.test(error)) return "the feed address was not found";
  if (/401|403|forbidden|unauthori[sz]ed/i.test(error)) return "the feed refused access";
  if (/timeout|timed out|deadline/i.test(error)) return "the source took too long to respond";
  if (/no usable|empty|no articles/i.test(error)) return "the feed returned no readable articles";
  if (/parse|decode|invalid|syntax/i.test(error)) return "the feed could not be read";
  return "the source could not be checked";
}

export function conversationReview(value: string): string {
  return ({
    "model-reviewed": "Checked by the writing model",
    "source-excerpt-preview": "Source excerpt preview",
    "creator-authored-unreviewed": "Written by the station owner · Not reviewed",
    "creator-edited-unreviewed": "Edited by the station owner · Not reviewed",
    "creator-authored-unverified": "Supplied by the station owner · Not verified",
  } as Record<string, string>)[value] || "Review status unavailable";
}

export function productionProblem(code?: string): string {
  return ({
    production_unconfigured: "AI work needs usage limits before new conversations can be made",
    production_period_inactive: "The usage limit period is not active",
    platform_cap: "The service’s usage limit has been used up",
    allowance_exhausted: "This station owner’s usage limit has been used up",
    owner_budget_exhausted: "This station owner’s usage limit has been used up",
    shared_budget_exhausted: "Shared AI work has reached its weekly usage limit",
    station_budget_exhausted: "This station’s usage limit has been used up",
    production_cost_unknown: "Earlier production costs need to be checked",
    payer_unavailable: "This station has no eligible owner to cover production",
    payer_not_allowed: "This station has no usage limit",
    plan_required: "This station’s owner needs access to make new conversations",
    model_unpriced: "Production pricing needs to be set",
    cost_bound_unavailable: "Production costs could not be estimated",
  } as Record<string, string>)[code || ""] || "New conversations could not be made";
}
