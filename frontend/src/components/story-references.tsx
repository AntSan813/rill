import { useState } from "react";
import { ArrowSquareOut, BookOpen, CaretDown } from "@phosphor-icons/react";
import Markdown from "react-markdown";
import type { StoryDocumentSnapshot } from "@/lib/models";
import { safeReferenceURL, storyReferenceAnchor } from "@/lib/story-reference-links";
import "@/components/story-references.css";

export function StoryMarkdown({ markdown }: { markdown: string }) {
  return <div className="story-markdown"><Markdown skipHtml urlTransform={url => safeReferenceURL(url) || ""} components={{
    a: ({ href, children }) => safeReferenceURL(href) ? <a href={safeReferenceURL(href)} target="_blank" rel="noopener noreferrer">{children}</a> : <span>{children}</span>,
    img: ({ alt }) => <span className="story-image-description">{alt || "Image omitted"}</span>,
    h1: ({ children }) => <h4>{children}</h4>,
    h2: ({ children }) => <h4>{children}</h4>,
    h3: ({ children }) => <h4>{children}</h4>,
  }}>{markdown}</Markdown></div>;
}

function FrozenStory({ value, scope }: { value: StoryDocumentSnapshot; scope: string }) {
  const [open, setOpen] = useState(false);
  return <details className="frozen-story" id={storyReferenceAnchor(scope, value.id)} onToggle={event => setOpen(event.currentTarget.open)}>
    <summary><BookOpen /><span><strong>{value.title}</strong><small>Saved revision {value.revision}</small></span><CaretDown /></summary>
    {open && <div className="frozen-story-body">
      <StoryMarkdown markdown={value.markdown} />
      {!!value.references?.length && <ul className="frozen-story-links">{value.references.map((reference, index) => <li key={reference.id || index}>{safeReferenceURL(reference.url) ? <a href={safeReferenceURL(reference.url)} target="_blank" rel="noopener noreferrer">{reference.title}<ArrowSquareOut /></a> : <span>{reference.title}</span>}</li>)}</ul>}
    </div>}
  </details>;
}

export function StoryReferences({ values, scope }: { values: StoryDocumentSnapshot[]; scope: string }) {
  if (!values.length) return null;
  return <section className="story-references" aria-label="Referenced stories"><h3>Referenced stories</h3>{values.map(value => <FrozenStory key={`${value.id}:${value.revision}`} value={value} scope={scope} />)}</section>;
}
