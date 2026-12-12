import { useEffect, useRef } from "react";
import { PlayTelemetry } from "@/lib/play-telemetry";

export function usePlayTelemetry(context: ConstructorParameters<typeof PlayTelemetry>[0], guest = false) {
  const ref = useRef<PlayTelemetry | null>(null);
  if (!ref.current) ref.current = new PlayTelemetry(context, guest);
  ref.current.configure(context);
  useEffect(() => ref.current!.attach(), []);
  return ref.current;
}
