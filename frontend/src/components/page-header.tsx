import type { CSSProperties, ReactNode } from "react";
import "@/components/page-header.css";

/** Every page opens with its title, an optional status line beneath it and its actions on the right. */
export function PageHeader({ title, status, actions, titleId, titleStyle, className }: { title: ReactNode; status?: ReactNode; actions?: ReactNode; titleId?: string; titleStyle?: CSSProperties; className?: string }) {
  return <header className={className ? `page-header ${className}` : "page-header"}>
    <div className="page-title"><h1 id={titleId} style={titleStyle}>{title}</h1>{status && <div className="page-status">{status}</div>}</div>
    {actions && <div className="page-actions">{actions}</div>}
  </header>;
}

/** A section's title, an optional line under it and its actions on the right. */
export function SectionHeading({ title, description, actions, titleId }: { title: ReactNode; description?: ReactNode; actions?: ReactNode; titleId?: string }) {
  return <div className="section-heading">
    <div><h2 id={titleId}>{title}</h2>{description && <p>{description}</p>}</div>
    {actions && <div className="section-heading-actions">{actions}</div>}
  </div>;
}

/** One titled card in a page's single column of sections. */
export function PageSection({ title, description, actions, children, className }: { title: string; description?: ReactNode; actions?: ReactNode; children: ReactNode; className?: string }) {
  return <section className={className ? `page-section ${className}` : "page-section"} aria-label={title}>
    <SectionHeading title={title} description={description} actions={actions} />
    {children}
  </section>;
}
