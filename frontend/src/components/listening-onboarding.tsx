import { ReportProblemButton } from "@/components/listener-reporter";
import { useEffect, useState, type ReactNode } from "react";
import { ArrowLeft, ArrowRight, Broadcast, Check, Headphones } from "@phosphor-icons/react";
import { Loader } from "@/components/loader";
import { Button } from "@/components/ui/button";
import { Badge } from "@/components/ui/badge";
import type { OnboardingController } from "@/hooks/use-onboarding";
import type { Channel } from "@/lib/models";
import "./onboarding.css";

type Props = { onboarding: OnboardingController; channels: Channel[]; playbackError: string; onListen: (station: Channel) => Promise<void>; onBrowse: () => void; children: ReactNode };

export function ListeningOnboarding({ onboarding, channels, playbackError, onListen, onBrowse, children }: Props) {
  const { data, loading, saving, error, change, refresh } = onboarding;
  const [editing, setEditing] = useState(false);
  const progress = data?.listening;
  const guided = progress?.status === "not_started" || progress?.status === "in_progress" && progress.step < 2 || editing;
  useEffect(() => {
    if (progress?.status === "not_started") void change("listening", { action: "start" }).catch(() => {});
  }, [progress?.status]);
  if (!data) return <>{!loading && error.listening && <div className="onboarding-toolbar"><span>{error.listening}</span><Button variant="ghost" onClick={() => void refresh()}>Retry listening setup</Button></div>}{children}</>;
  if (!guided) return <><div className="onboarding-toolbar"><span>Choose what you want to hear.</span><Button variant="ghost" onClick={() => { if (progress!.status === "dismissed") void change("listening", { action: "resume" }).then(value => { if (value) setEditing(true); }).catch(() => {}); else setEditing(true); }}>{progress!.status === "completed" ? "Edit listening interests" : "Resume listening setup"}</Button>{progress!.status === "in_progress" && <Button variant="ghost" disabled={saving.listening} onClick={() => void change("listening", { action: "dismiss" }).catch(() => {})}>Skip setup</Button>}{error.listening && <span role="alert">{error.listening}<ReportProblemButton fromError /></span>}</div>{children}</>;
  return <ListeningSetup key={editing ? "edit" : "setup"} onboarding={onboarding} channels={channels} playbackError={playbackError} onListen={onListen} onBrowse={onBrowse} onClose={() => setEditing(false)} editing={editing} saving={saving.listening} />;
}

function ListeningSetup({ onboarding, channels, playbackError, onListen, onBrowse, onClose, editing, saving }: Omit<Props, "children"> & { onClose: () => void; editing: boolean; saving: boolean }) {
  const { data, change, error, refresh } = onboarding;
  const progress = data!.listening;
  const [interests, setInterests] = useState(() => [...progress.choices.topic_ids]);
  const [step, setStep] = useState(editing ? 0 : Math.min(progress.step, 1));
  const [starting, setStarting] = useState("");
  const [playError, setPlayError] = useState("");
  const available = data!.stations.flatMap(starter => { const station = channels.find(station => station.id === starter.id); return station ? [{ starter, station }] : []; });
  const saveInterests = async () => {
    const value = await change("listening", { action: "save", step: 1, listening: { topic_ids: interests, station_id: progress.choices.station_id } });
    if (value) setStep(1);
  };
  const listen = async (station: Channel) => {
    setStarting(station.id); setPlayError("");
    try { const saved = await change("listening", { action: "save", step: 2, listening: { topic_ids: interests, station_id: station.id } }); if (saved) { onClose(); await onListen(station); } }
    catch (error) { setPlayError(error instanceof Error ? error.message : "This station could not start. Please try again."); }
    finally { setStarting(""); }
  };
  const dismiss = async () => {
    const saved = await change("listening", { action: "save", listening: { topic_ids: interests, station_id: progress.choices.station_id } });
    if (saved && (editing || await change("listening", { action: "dismiss" }))) onClose();
  };
  const reload = async () => { const value = await refresh(); if (value) { setInterests([...value.listening.choices.topic_ids]); setStep(Math.min(value.listening.step, 1)); } };
  return <section className="listening-onboarding" aria-label="Listening setup">
    <div className="onboarding-heading"><div><span className="eyebrow">YOUR LISTENING SPACE</span><h1>{step === 0 ? "What keeps you curious?" : "Find your first conversation."}</h1>{step === 0 && <p>Choose interests for starter station suggestions.</p>}</div><Button variant="ghost" disabled={saving || !!starting} onClick={() => void dismiss().catch(() => {})}>{editing ? "Close setup" : "Skip setup"}</Button></div>
    <div className="onboarding-step-label"><span className={step === 0 ? "active" : ""}>01 · Interests</span><ArrowRight /><span className={step === 1 ? "active" : ""}>02 · Listen</span></div>
    {step === 0 ? <><div className="onboarding-interests" role="group" aria-label="Listening interests">{data!.topics.filter(topic => topic.enabled).map(topic => <label key={topic.id}><input type="checkbox" disabled={saving} checked={interests.includes(topic.id)} onChange={event => setInterests(values => event.target.checked ? [...values, topic.id] : values.filter(id => id !== topic.id))} /><span><strong>{topic.name}</strong>{topic.description && <small>{topic.description}</small>}</span>{interests.includes(topic.id) && <Check aria-hidden="true" />}</label>)}</div>{!data!.topics.length && <p className="onboarding-note">The catalog has no interests to choose yet. You can still explore available starter stations.</p>}<div className="onboarding-actions"><Button disabled={saving} onClick={() => void saveInterests().catch(() => {})}>{saving ? <Loader /> : <ArrowRight />}Show starter stations</Button></div></> : <><Button className="onboarding-back" variant="ghost" disabled={saving || !!starting} onClick={() => setStep(0)}><ArrowLeft />Edit interests</Button><div className="onboarding-starters">{available.map(({ starter, station }) => <article key={station.id}><span className="onboarding-station-icon"><Broadcast /></span><div><h2>{station.name}</h2><p>{station.description}</p><div className="station-topic-tags">{data!.topics.filter(topic => starter.topic_ids.includes(topic.id)).map(topic => <Badge key={topic.id} variant="secondary">{topic.name}</Badge>)}</div><small>{station.hosts.map(host => host.name).join(" & ")}</small></div><Button disabled={saving || !!starting} onClick={() => void listen(station)} aria-label={`Listen to ${station.name}`}>{starting === station.id ? <Loader /> : <Headphones />}Listen</Button></article>)}</div>{!available.length && <div className="onboarding-empty"><h2>No starter stations yet.</h2><p>Browse the stations currently available to your account.</p><Button variant="outline" onClick={onBrowse}>Browse stations</Button></div>}</>}
    {(error.listening || playError || playbackError) && <div className="onboarding-error" role="alert"><p>{error.listening || playError || playbackError}</p><Button variant="outline" disabled={saving || !!starting} onClick={() => void reload()}>Reload saved choices</Button><ReportProblemButton fromError /></div>}
  </section>;
}
