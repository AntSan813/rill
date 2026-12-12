import { useEffect, useRef } from "react";
import { flushSync } from "react-dom";
import { reducedMotion } from "@/lib/motion";

function visibleTitle(title?: HTMLElement) {
  if (!title?.isConnected || !title.getClientRects().length) return false;
  const bounds = title.getBoundingClientRect();
  const list = title.closest(".story-library")?.getBoundingClientRect();
  return bounds.bottom > Math.max(0, list?.top || 0) && bounds.top < Math.min(innerHeight, list?.bottom ?? innerHeight)
    && bounds.right > 0 && bounds.left < innerWidth;
}

/** A row remains behind the dialog, so only one side can carry the name in each snapshot. */
export function useStoryTitleTransition() {
  const title = useRef<HTMLHeadingElement>(null);
  const origin = useRef<{ title: HTMLElement; trigger: HTMLElement } | undefined>(undefined);
  const active = useRef<ViewTransition | null>(null);
  const cleanup = useRef(() => {});

  useEffect(() => () => { active.current?.skipTransition(); cleanup.current(); }, []);

  const move = (update: () => void, from?: HTMLElement | null, to?: () => HTMLElement | null | undefined) => {
    active.current?.skipTransition();
    cleanup.current();
    active.current = null; cleanup.current = () => {};
    if (!from || !to || reducedMotion() || typeof document.startViewTransition !== "function") { update(); return; }
    const root = document.documentElement;
    let destination: HTMLElement | null | undefined;
    root.dataset.storyTransition = "true";
    from.style.viewTransitionName = "story-title";
    const clear = () => {
      from.style.removeProperty("view-transition-name");
      destination?.style.removeProperty("view-transition-name");
      delete root.dataset.storyTransition;
    };
    cleanup.current = clear;
    const transition = document.startViewTransition(() => {
      if (active.current !== transition) return;
      flushSync(update);
      from.style.removeProperty("view-transition-name");
      destination = to();
      if (destination) destination.style.viewTransitionName = "story-title";
    });
    active.current = transition;
    void transition.ready.catch(() => {});
    const finish = () => {
      if (active.current !== transition) return;
      clear(); active.current = null; cleanup.current = () => {};
    };
    void transition.finished.then(finish, finish);
  };

  return {
    title,
    open: (update: () => void, trigger?: HTMLElement) => {
      const rowTitle = trigger?.closest(".library-story")?.querySelector<HTMLElement>("h3");
      origin.current = rowTitle && trigger ? { title: rowTitle, trigger } : undefined;
      move(update, visibleTitle(rowTitle || undefined) ? rowTitle : undefined, () => title.current);
    },
    close: (update: () => void) => {
      const rowTitle = origin.current?.title;
      move(update, visibleTitle(rowTitle) ? title.current : undefined, () => rowTitle);
    },
    restoreFocus: (event: Event) => {
      const trigger = origin.current?.trigger;
      if (trigger?.isConnected) { event.preventDefault(); trigger.focus({ preventScroll: true }); }
      origin.current = undefined;
    },
  };
}
