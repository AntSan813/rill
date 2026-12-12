import { useLayoutEffect, useState, type ComponentProps } from "react";
import { SelectContent } from "@/components/ui/select";

export function useAIPickerBoundary() {
  const [boundary, setBoundary] = useState<Element | null>(null);
  useLayoutEffect(() => {
    // This viewport ends above both the player and the phone navigation.
    setBoundary(document.querySelector(".admin-area-panel"));
  }, []);
  return boundary;
}

export function AISelectContent(props: ComponentProps<typeof SelectContent>) {
  const collisionBoundary = useAIPickerBoundary();
  return <SelectContent {...props} className="voice-select-content system-ai-select" collisionBoundary={collisionBoundary} collisionPadding={8} />;
}
