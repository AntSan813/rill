import { useLayoutEffect, useRef, type ComponentProps } from "react";
import { cn } from "@/lib/utils";

const fitContent = (element: HTMLTextAreaElement) => {
  element.style.height = "auto";
  element.style.height = `${element.scrollHeight + element.offsetHeight - element.clientHeight}px`;
};

export function Textarea({ className, value, rows = 3, ...props }: ComponentProps<"textarea">) {
  const field = useRef<HTMLTextAreaElement>(null);
  useLayoutEffect(() => { if (field.current) fitContent(field.current); }, [value]);
  useLayoutEffect(() => {
    const element = field.current;
    if (!element) return;
    let width = element.clientWidth;
    let frame = 0;
    const observer = new ResizeObserver(() => {
      if (element.clientWidth !== width) {
        width = element.clientWidth;
        cancelAnimationFrame(frame);
        frame = requestAnimationFrame(() => fitContent(element));
      }
    });
    observer.observe(element);
    return () => { observer.disconnect(); cancelAnimationFrame(frame); };
  }, []);
  return <textarea ref={field} data-slot="textarea" className={cn("form-textarea", className)} value={value} rows={rows} {...props} />;
}
