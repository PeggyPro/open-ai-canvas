import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Alert, App, Button, Checkbox, Input, Select, Spin, Tabs, Tag } from "antd";
import { AudioLines, Check, FileAudio, FolderOpen, RefreshCw, Upload } from "lucide-react";
import { useTranslation } from "react-i18next";
import { AppModal } from "@/components/ui/product/app-modal";
import { AssetLibraryPickerModal } from "@/components/assets/asset-library-picker-modal";
import { ASSET_CATEGORY_LABELS } from "@/lib/asset-category";
import { workspaceTeamId } from "@/lib/workspace-routes";
import { assertCurrentUserSession, captureUserSession } from "@/lib/user-scope";
import { canPublishVoice, validVoiceSample, voiceLibraryItems } from "@/lib/voice-studio";
import { listVoiceProfiles, type VoiceProfile } from "@/services/api/projects";
import { getResourceAccess, resolveResourceAccessURL, resourceIdFromStorageKey, resourceStorageKey, uploadResourceFile } from "@/services/api/resources";
import { getVoiceStudioCatalog, importVoiceStudioProfile, publishVoiceStudioProfile, speakVoiceStudioLine, voiceProfilesKey } from "@/services/api/voice-studio";
import { useUserStore } from "@/stores/use-user-store";

type Selection = {
    character?: string;
    currentId?: string;
    onPick?: (profile: VoiceProfile) => Promise<void> | void;
};
type VoiceSample = { name: string; resourceId: string; file?: File };
type Tab = "library" | "import" | "create";

export function VoiceLibraryButton({ disabled, size, ...selection }: Selection & { disabled?: boolean; size?: "small" }) {
    const user = useUserStore((state) => state.user);
    const { t } = useTranslation();
    const [open, setOpen] = useState(false);
    if (!user?.id || workspaceTeamId) return null;
    return (
        <>
            <Button disabled={disabled} size={size} icon={<AudioLines className="size-4" />} onClick={() => setOpen(true)}>
                {t("library.voices.title")}
            </Button>
            {open && <VoiceLibraryDialog key={user.id} userId={user.id} admin={user.role === "admin"} onClose={() => setOpen(false)} {...selection} />}
        </>
    );
}

function SamplePlayer({ sample }: { sample: VoiceSample }) {
    const { t } = useTranslation();
    const [source, setSource] = useState("");
    const [error, setError] = useState(false);
    useEffect(() => {
        let active = true;
        const url = sample.file ? URL.createObjectURL(sample.file) : "";
        setError(false);
        setSource(url);
        if (!url && sample.resourceId) {
            getResourceAccess(resourceStorageKey(sample.resourceId), "display", "playback")
                .then((access) => {
                    if (active) setSource(resolveResourceAccessURL(access.url));
                })
                .catch(() => {
                    if (active) setError(true);
                });
        }
        return () => {
            active = false;
            if (url) URL.revokeObjectURL(url);
        };
    }, [sample.file, sample.resourceId]);
    if (error)
        return (
            <p role="alert" className="text-xs text-destructive">
                {t("library.voices.playError")}
            </p>
        );
    return source ? <audio controls preload="metadata" className="h-10 w-full" aria-label={sample.name} src={source} onError={() => setError(true)} /> : <Spin size="small" />;
}

function VoiceLibraryDialog({ userId, admin, character, currentId, onPick, onClose }: Selection & { userId: string; admin: boolean; onClose: () => void }) {
    const { t } = useTranslation();
    const { message } = App.useApp();
    const client = useQueryClient();
    const [tab, setTab] = useState<Tab>("library");
    const [selectedId, setSelectedId] = useState(currentId);
    const [text, setText] = useState("");
    const [instruct, setInstruct] = useState("");
    const [sample, setSample] = useState<VoiceSample>();
    const [name, setName] = useState("");
    const [refText, setRefText] = useState("");
    const [confirmed, setConfirmed] = useState(false);
    const [picking, setPicking] = useState(false);
    const fileInput = useRef<HTMLInputElement>(null);
    const localKey = voiceProfilesKey(userId);
    const profiles = useQuery({ queryKey: localKey, queryFn: ({ signal }) => listVoiceProfiles(signal) });
    const remote = useQuery({
        queryKey: ["voice-studio", userId],
        queryFn: ({ signal }) => getVoiceStudioCatalog(signal),
        enabled: admin,
        retry: false,
        refetchOnWindowFocus: false,
    });
    const catalog = admin && !remote.isError ? remote.data : undefined;
    const channelId = catalog?.channelId;
    const modelLabel = catalog?.model === "indextts2" ? "IndexTTS 2.5" : catalog?.model;
    const items = voiceLibraryItems(profiles.data?.profiles ?? [], catalog);
    const selected = items.find((item) => item.profile.id === selectedId) ?? items[0];
    const speak = useMutation({ mutationFn: speakVoiceStudioLine, retry: false });
    const save = useMutation({
        mutationFn: async (remoteId?: string) => {
            if (!channelId) throw new Error(t("library.voices.unavailable"));
            if (remoteId) return importVoiceStudioProfile({ channelId, remoteId });
            if (!sample || !confirmed) throw new Error(t("library.voices.consent"));
            const session = captureUserSession();
            let sampleResourceId = sample.resourceId;
            if (sample.file) {
                const resource = await uploadResourceFile(sample.file, "audio", { fileName: sample.name });
                assertCurrentUserSession(session);
                sampleResourceId = resource.id;
                setSample({ resourceId: resource.id, name: sample.name });
            }
            return publishVoiceStudioProfile({ channelId, sampleResourceId, name: name.trim(), refText: refText.trim(), confirmed: true });
        },
        retry: false,
        onSuccess: async (profile, remoteId) => {
            client.setQueryData<{ profiles: VoiceProfile[] }>(localKey, (old) => ({ profiles: [profile, ...(old?.profiles || []).filter((item) => item.id !== profile.id)] }));
            setSelectedId(profile.id);
            setTab("library");
            speak.reset();
            if (!remoteId) {
                setName("");
                setSample(undefined);
                setRefText("");
                setConfirmed(false);
            }
            message.success(t("library.voices.saved", { name: profile.name }));
            await Promise.all([client.invalidateQueries({ queryKey: localKey }), remote.refetch()]);
        },
        onError: () => setConfirmed(false),
    });
    const pick = useMutation({
        mutationFn: async (profile: VoiceProfile) => onPick?.(profile),
        onSuccess: onClose,
        retry: false,
    });
    const busy = save.isPending || pick.isPending || speak.isPending;
    const refreshing = profiles.isFetching || (admin && remote.isFetching);
    const refresh = () => {
        save.reset();
        pick.reset();
        setConfirmed(false);
        void profiles.refetch();
        if (admin) void remote.refetch();
    };
    const chooseSample = (next: VoiceSample) => {
        setSample(next);
        setConfirmed(false);
        setRefText("");
        save.reset();
    };
    const title = t("library.voices.title");
    return (
        <AppModal
            open
            centered
            title={
                <span className="flex items-center gap-2">
                    <AudioLines className="size-5" />
                    {title}
                </span>
            }
            width={730}
            footer={null}
            onCancel={busy ? undefined : onClose}
            closable={!busy}
            keyboard={!busy}
            mask={{ closable: false }}
        >
            <div className="flex items-center justify-between gap-3">
                <span className="text-xs text-muted-foreground">{character ? t("library.voices.choosing", { name: character }) : t("library.voices.subtitle")}</span>
                <Button size="small" loading={refreshing} disabled={busy} icon={<RefreshCw className="size-3.5" />} onClick={refresh}>
                    {t("common.refresh")}
                </Button>
            </div>
            {admin ? (
                <Tabs
                    activeKey={tab}
                    onChange={(key) => {
                        setTab(key as Tab);
                        setConfirmed(false);
                        save.reset();
                        pick.reset();
                    }}
                    items={[
                        { key: "library", label: t("library.voices.myVoices"), disabled: busy },
                        { key: "import", label: t("library.voices.importTab"), disabled: busy },
                        { key: "create", label: t("library.voices.createTab"), disabled: busy },
                    ]}
                />
            ) : null}
            <div className="thin-scrollbar max-h-[min(65dvh,600px)] space-y-4 overflow-y-auto p-1">
                {admin && remote.error && <Alert type="warning" title={t("library.voices.unavailable")} description={remote.error.message} />}
                {profiles.error && <Alert type="error" title={profiles.error.message} />}
                {save.error && <Alert type="error" title={save.error.message} description={tab === "create" ? t("library.voices.reconcile") : undefined} />}
                {pick.error && <Alert type="error" title={pick.error.message} />}
                {tab === "library" &&
                    (profiles.isLoading ? (
                        <Spin />
                    ) : !selected ? (
                        <div className="grid justify-items-center gap-3 px-4 py-8 text-center">
                            <FileAudio className="size-8 text-muted-foreground" />
                            <div>{t("library.voices.empty")}</div>
                            {admin ? (
                                <Button type="primary" onClick={() => setTab("import")}>
                                    {t("library.voices.importTab")}
                                </Button>
                            ) : null}
                        </div>
                    ) : (
                        <>
                            <Select
                                className="w-full"
                                aria-label={t("library.voices.myVoices")}
                                value={selected.profile.id}
                                disabled={busy}
                                showSearch={{ optionFilterProp: "label" }}
                                options={items.map(({ profile, fixed, binding }) => ({
                                    value: profile.id,
                                    label: [profile.name, fixed ? "VoiceStudio" : t("library.voices.sample"), binding?.remoteId, binding && t(`library.voices.${binding.status}`)].filter(Boolean).join(" · "),
                                }))}
                                onChange={(id: string) => {
                                    setSelectedId(id);
                                    speak.reset();
                                    pick.reset();
                                }}
                            />
                            <div className="space-y-3 rounded-[var(--r-lg)] border border-border p-4">
                                <div className="flex flex-wrap items-center justify-between gap-2">
                                    <strong className="break-all">{selected.profile.name}</strong>
                                    {selected.fixed ? <Tag color={selected.available ? "success" : "warning"}>{t(`library.voices.${selected.binding?.status ?? (refreshing ? "checking" : "unavailable")}`)}</Tag> : <Tag>{t("library.voices.sample")}</Tag>}
                                </div>
                                <SamplePlayer key={`${selected.profile.id}:${profiles.dataUpdatedAt}`} sample={{ resourceId: selected.profile.sampleResourceId!, name: selected.profile.name }} />
                                <p className="text-xs leading-5 text-muted-foreground">{selected.fixed ? t("library.voices.fixedHint") : t("library.voices.sampleHint")}</p>
                                {admin && !selected.fixed && !sample && (
                                    <Button
                                        size="small"
                                        disabled={busy}
                                        onClick={() => {
                                            chooseSample({ name: selected.profile.name, resourceId: selected.profile.sampleResourceId! });
                                            setTab("create");
                                        }}
                                    >
                                        {t("library.voices.useSample")}
                                    </Button>
                                )}
                            </div>
                            {admin && selected.fixed && selected.available && (
                                <div className="space-y-2">
                                    <div className="text-sm font-medium">{[t("library.voices.tryTitle"), modelLabel].filter(Boolean).join(" · ")}</div>
                                    <Input.TextArea
                                        autoSize={{ minRows: 2, maxRows: 3 }}
                                        value={text}
                                        maxLength={300}
                                        disabled={busy}
                                        placeholder={t("library.voices.line")}
                                        aria-label={t("library.voices.line")}
                                        onChange={(event) => {
                                            setText(event.target.value);
                                            speak.reset();
                                        }}
                                    />
                                    <Input
                                        value={instruct}
                                        maxLength={240}
                                        disabled={busy}
                                        placeholder={t("library.voices.mood")}
                                        aria-label={t("library.voices.mood")}
                                        onChange={(event) => {
                                            setInstruct(event.target.value);
                                            speak.reset();
                                        }}
                                    />
                                    <Button loading={speak.isPending} disabled={busy || refreshing || !text.trim()} onClick={() => speak.mutate({ voiceProfileId: selected.profile.id, text: text.trim(), instruct: instruct.trim() })}>
                                        {t("library.voices.speak")}
                                    </Button>
                                    {speak.error && <Alert type="error" title={speak.error.message} />}
                                    {speak.data && speak.variables?.voiceProfileId === selected.profile.id && <SamplePlayer key={speak.data.resourceId} sample={{ resourceId: speak.data.resourceId, name: text }} />}
                                </div>
                            )}
                            {onPick && (
                                <div className="flex justify-end border-t border-border pt-3">
                                    <Button
                                        type="primary"
                                        icon={<Check className="size-4" />}
                                        disabled={busy || refreshing || !selected.available || currentId === selected.profile.id}
                                        loading={pick.isPending}
                                        onClick={() => pick.mutate(selected.profile)}
                                    >
                                        {currentId === selected.profile.id ? t("library.voices.bound") : t("library.voices.bind", { name: character })}
                                    </Button>
                                </div>
                            )}
                        </>
                    ))}
                {admin && tab === "import" && (
                    <>
                        <p className="text-xs leading-5 text-muted-foreground">{t("library.voices.importHint")}</p>
                        {remote.isLoading ? (
                            <Spin />
                        ) : (
                            catalog && (
                                <>
                                    <div className="font-medium">{[catalog.channelName, modelLabel].filter(Boolean).join(" · ")}</div>
                                    {!catalog.profiles?.length && <p>{t("library.voices.empty")}</p>}
                                    {catalog.profiles?.map((profile) => (
                                        <div key={profile.id} className="flex items-center justify-between gap-3 border-b border-border pb-3">
                                            <div className="min-w-0">
                                                <div className="break-all font-medium">{profile.name}</div>
                                                <div className="text-xs text-muted-foreground">{[profile.language, profile.kind, profile.id].filter(Boolean).join(" · ")}</div>
                                            </div>
                                            {profile.voiceProfileId ? (
                                                <Button
                                                    size="small"
                                                    disabled={busy}
                                                    onClick={() => {
                                                        setSelectedId(profile.voiceProfileId);
                                                        setTab("library");
                                                        speak.reset();
                                                    }}
                                                >
                                                    {t("library.voices.imported")}
                                                </Button>
                                            ) : profile.kind === "clone" ? (
                                                <Button size="small" loading={save.isPending && save.variables === profile.id} disabled={!channelId || busy || refreshing} onClick={() => save.mutate(profile.id)}>
                                                    {t("library.voices.import")}
                                                </Button>
                                            ) : (
                                                <Tag>{t("library.voices.design")}</Tag>
                                            )}
                                        </div>
                                    ))}
                                </>
                            )
                        )}
                    </>
                )}
                {admin && tab === "create" && (
                    <>
                        <p className="text-xs leading-5 text-muted-foreground">{t("library.voices.versionHint")}</p>
                        <Input
                            value={name}
                            maxLength={80}
                            disabled={busy}
                            placeholder={t("library.voices.name")}
                            aria-label={t("library.voices.name")}
                            onChange={(event) => {
                                setName(event.target.value);
                                setConfirmed(false);
                            }}
                        />
                        <div className="flex flex-wrap items-center gap-2">
                            <Button disabled={busy} icon={<Upload className="size-4" />} onClick={() => fileInput.current?.click()}>
                                {t("library.voices.upload")}
                            </Button>
                            <Button disabled={busy} icon={<FolderOpen className="size-4" />} onClick={() => setPicking(true)}>
                                {t("library.voices.fromAssets")}
                            </Button>
                            <input
                                hidden
                                type="file"
                                accept=".wav,audio/wav,audio/x-wav"
                                ref={fileInput}
                                onChange={(event) => {
                                    const file = event.target.files?.[0];
                                    event.target.value = "";
                                    if (!file) return;
                                    if (!validVoiceSample(file)) {
                                        message.error(t("library.voices.wavHint"));
                                        return;
                                    }
                                    chooseSample({ name: file.name, resourceId: "", file });
                                }}
                            />
                        </div>
                        <p className="text-xs leading-5 text-muted-foreground">{t("library.voices.wavHint")}</p>
                        {sample && (
                            <div className="space-y-2">
                                <p className="break-all text-sm">{sample.name}</p>
                                <SamplePlayer sample={sample} />
                            </div>
                        )}
                        <Input.TextArea
                            value={refText}
                            maxLength={1000}
                            disabled={busy}
                            autoSize={{ minRows: 3, maxRows: 6 }}
                            placeholder={t("library.voices.transcript")}
                            aria-label={t("library.voices.transcript")}
                            onChange={(event) => {
                                setRefText(event.target.value);
                                setConfirmed(false);
                            }}
                        />
                        <Checkbox checked={confirmed} disabled={busy || !sample || !channelId || refreshing} onChange={(event) => setConfirmed(event.target.checked)}>
                            {t("library.voices.consent")}
                        </Checkbox>
                        <div className="flex justify-end">
                            <Button
                                type="primary"
                                disabled={busy || refreshing || !canPublishVoice({ channelId, name, refText, confirmed, hasSample: Boolean(sample?.file || sample?.resourceId) })}
                                loading={save.isPending}
                                onClick={() => save.mutate(undefined)}
                            >
                                {t("library.voices.publish")}
                            </Button>
                        </div>
                        {picking && (
                            <AssetLibraryPickerModal
                                open
                                remoteLibrary
                                remoteKind="audio"
                                acceptRemoteItems
                                multiple={false}
                                items={[]}
                                categoryLabels={ASSET_CATEGORY_LABELS}
                                title={t("library.voices.fromAssets")}
                                onClose={() => setPicking(false)}
                                remoteItemDisabledReason={(asset) =>
                                    asset.kind === "audio" && resourceIdFromStorageKey(asset.data.storageKey) && validVoiceSample({ type: asset.data.mimeType, size: asset.data.bytes }) ? undefined : t("library.voices.wavHint")
                                }
                                onConfirm={([selected], picked) => {
                                    const asset = picked?.find((item) => item.id === selected)?.asset;
                                    const resourceId = asset?.kind === "audio" ? resourceIdFromStorageKey(asset.data.storageKey) : "";
                                    if (asset?.kind !== "audio" || !resourceId || !validVoiceSample({ type: asset.data.mimeType, size: asset.data.bytes })) {
                                        throw new Error(t("library.voices.wavHint"));
                                    }
                                    chooseSample({ name: asset.title, resourceId });
                                    setPicking(false);
                                }}
                            />
                        )}
                    </>
                )}
            </div>
        </AppModal>
    );
}
