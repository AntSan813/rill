import { ReportProblemButton } from "@/components/listener-reporter";
import { Children, cloneElement, isValidElement, useLayoutEffect, useRef, useState, type ComponentProps, type ReactNode } from "react";
import { Button } from "@/components/ui/button";
import { SuccessIcon } from "@/components/success-icon";
import { readMotion } from "@/lib/motion";

/** Keep closing editors visible long enough to acknowledge the accepted save. */
export function useSaveFeedback() {
  const [success, setSuccess] = useState(0);
  const finish = useRef<((accepted?: boolean) => void) | null>(null);
  useLayoutEffect(() => () => finish.current?.(), []);
  const showSuccess = (signal: AbortSignal) => new Promise<boolean>(resolve => {
    if (signal.aborted) { resolve(false); return; }
    finish.current?.();
    setSuccess(value => value + 1);
    const motion = readMotion();
    const aborted = () => done(false);
    const done = (accepted = false) => { clearTimeout(timer); signal.removeEventListener("abort", aborted); finish.current = null; resolve(accepted); };
    const timer = window.setTimeout(() => done(!signal.aborted), motion.standard + motion.gentle);
    finish.current = done;
    signal.addEventListener("abort", aborted, { once: true });
  });
  return { success, showSuccess };
}

export function StationFormActions({ error, status, success = 0, children }: { error?: string; status?: ReactNode; success?: number; children: ReactNode }) {
  const footer = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => { if (error) footer.current?.scrollIntoView({ block: "nearest", behavior: "instant" }); }, [error]);
  return <div className="station-editor-footer" ref={footer}>
    {error && <p className="voice-form-error" role="alert">{error}<ReportProblemButton fromError /></p>}
    <div className="station-editor-actions">
      {status && <p className="form-save-state" role="status">{status}</p>}
      <div className="form-buttons">{Children.map(children, child => isValidElement<ComponentProps<typeof Button>>(child) && child.type === Button && child.props.type !== "button" ? cloneElement(child, {}, <SuccessIcon success={success} />, child.props.children) : child)}</div>
    </div>
  </div>;
}
