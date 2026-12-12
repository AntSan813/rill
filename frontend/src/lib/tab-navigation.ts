import type { KeyboardEvent } from "react";

/** Horizontal tabs support the same keyboard navigation as the Radix panels. */
export function navigateTabs(event:KeyboardEvent<HTMLDivElement>) {
  if(!["ArrowLeft","ArrowRight","Home","End"].includes(event.key))return;
  const tabs=Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>('[role="tab"]'));
  const current=tabs.indexOf(event.target as HTMLButtonElement);
  if(current<0||!tabs.length)return;
  const index=event.key==="Home"?0:event.key==="End"?tabs.length-1:(current+(event.key==="ArrowRight"?1:-1)+tabs.length)%tabs.length;
  event.preventDefault();tabs[index].focus();tabs[index].click();
}
