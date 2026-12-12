/**
 * Beta surfaces that stay in the product, visible but switched off, until the
 * invited beta needs them. Flip a flag to bring its surface back.
 */
export const betaFeatures = {
  /** Interests-first onboarding on the listening page. */
  interestsOnboarding: false,
  /** Configuration is available; persisted serving defaults remain disabled. */
  advertising: true,
  /** The complimentary-plan banner above every page; plan details stay in the account menu. */
  planBanner: false,
} as const;
