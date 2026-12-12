export function Loader({ placement = "inline" }: { placement?: "inline" | "panel" }) {
  return <svg className="loading-indicator" data-placement={placement} width="1em" height="1em" viewBox="0 0 24 24" preserveAspectRatio="none" fill="none" stroke="currentColor" strokeWidth="1" aria-hidden="true" focusable="false">
    <path className="loading-track" d="M0 12h24" vectorEffect="non-scaling-stroke" />
    <path className="loading-sweep" d="M0 12h6" vectorEffect="non-scaling-stroke" />
  </svg>;
}
