import { Select as Primitive } from "radix-ui";
import { CaretDown, CaretUp, Check } from "@phosphor-icons/react";
import type { ComponentProps } from "react";

export const Select = Primitive.Root;
export const SelectValue = Primitive.Value;
export function SelectTrigger({ children, ...props }: ComponentProps<typeof Primitive.Trigger>) {
  return <Primitive.Trigger data-slot="select-trigger" className="voice-select-trigger" {...props}>
    {children}<Primitive.Icon><CaretDown /></Primitive.Icon>
  </Primitive.Trigger>;
}
export function SelectContent({ children, ...props }: ComponentProps<typeof Primitive.Content>) {
  return <Primitive.Portal><Primitive.Content data-slot="select-content" className="voice-select-content" position="popper" sideOffset={6} {...props}>
    <Primitive.ScrollUpButton className="voice-select-scroll"><CaretUp /></Primitive.ScrollUpButton>
    <Primitive.Viewport>{children}</Primitive.Viewport>
    <Primitive.ScrollDownButton className="voice-select-scroll"><CaretDown /></Primitive.ScrollDownButton>
  </Primitive.Content></Primitive.Portal>;
}
export function SelectItem({ children, ...props }: ComponentProps<typeof Primitive.Item>) {
  return <Primitive.Item className="voice-select-item" {...props}><Primitive.ItemText>{children}</Primitive.ItemText><Primitive.ItemIndicator><Check /></Primitive.ItemIndicator></Primitive.Item>;
}
