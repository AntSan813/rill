import { useEffect, useRef, useState } from "react";
import { LinkSimple } from "@phosphor-icons/react";
import { Button } from "@/components/ui/button";
import { SuccessIcon } from "@/components/success-icon";
import { Input } from "@/components/ui/input";
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { shareLink } from "@/lib/share-links";

/** `privateTo` names who can open the link when it leads somewhere private. */
export function ShareLink({ station, publication, privateTo }: { station: string; publication?: string; privateTo?: string }) {
  const [open, setOpen] = useState(false), [copied, setCopied] = useState(0);
  const alive = useRef(true); useEffect(() => { alive.current = true; return () => { alive.current = false; }; }, []);
  const link = shareLink(station, publication);
  const copy = async () => {
    try { await navigator.clipboard.writeText(link); if (alive.current) setCopied(value => value + 1); }
    catch { if (alive.current) setOpen(true); }
  };
  return <div className="share-link"><Button variant="outline" onClick={() => void copy()} aria-label={publication ? "Copy publication link" : "Copy station link"}><SuccessIcon success={copied}><LinkSimple /></SuccessIcon>{copied ? "Link copied" : "Copy link"}</Button>
    <Dialog open={open} onOpenChange={setOpen}><DialogContent className="studio-dialog creator-share-dialog"><DialogHeader><DialogTitle>{publication ? "Link to this saved version" : "Link to this station"}</DialogTitle><DialogDescription>{privateTo ? `${privateTo} can open it. Copying a link does not change its audience.` : publication ? "Listeners sign in to open it. The station's sharing and this version's audience still apply." : "Listeners sign in to open it. Only people who can hear this station can open it."}</DialogDescription></DialogHeader><label>Link to copy<Input readOnly autoFocus value={link} onFocus={event => event.currentTarget.select()} /></label></DialogContent></Dialog>
  </div>;
}
