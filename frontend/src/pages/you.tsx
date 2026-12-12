import { useNavigate } from "react-router";
import { ListeningInsights, PlaybackPreferences } from "@/components/user-settings";
import { stationPath } from "@/lib/share-links";
import { useShell } from "@/shell-context";

export function ListeningPage() {
  const shell = useShell();
  const navigate = useNavigate();
  return <ListeningInsights channels={shell.channels} onOpenStation={id => navigate(stationPath(id), { viewTransition: true })} onPlayHistory={entry => void shell.playHistory(entry)} />;
}

export function PreferencesPage() {
  const shell = useShell();
  return <PlaybackPreferences player={shell.player} station={shell.channel} />;
}
