import * as React from "react";
import { cn } from "@/lib/utils";

// Field visuals (height, border, fill, focus) live in one shared rule in studio.css,
// so inputs, text areas and selects stay identical everywhere.
function Input({ className, type, ...props }: React.ComponentProps<"input">) {
  return (
    <input
      type={type}
      data-slot="input"
      className={cn(
        "w-full min-w-0 transition-colors outline-none file:inline-flex file:h-6 file:border-0 file:bg-transparent file:text-sm file:font-medium file:text-foreground placeholder:text-muted-foreground disabled:pointer-events-none disabled:cursor-not-allowed aria-invalid:border-destructive",
        className,
      )}
      {...props}
    />
  );
}

export { Input };
