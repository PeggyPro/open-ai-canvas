import { useEffect, useRef, useState } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { App, Button, Input, Select } from "antd";
import { AudioLines, Headphones, Mic, VolumeX, X } from "lucide-react";

import { AppModal } from "@/components/ui/product/app-modal";
import { getSegmentDialogue, updateSegmentDialogue, type DramaCast, type DramaSegment, type SegmentDialogueChange, type SegmentDialogueLine } from "@/services/api/drama";
import { listVoiceProfiles } from "@/services/api/projects";
import { voiceProfilesKey } from "@/services/api/voice-studio";
import { useUserStore } from "@/stores/use-user-store";
import { mediaBusy, useResourceMediaUrl } from "../drama-shared";
import { useDramaInvalidate } from "./use-studio";

type Props = { projectId: string; episodeId: string; segment: DramaSegment; castById: Map<string, DramaCast>; busy: boolean };
type Draft = Pick<SegmentDialogueLine, "castId" | "instruct">;
type Recording = Draft & { shotId: string };
type Action = { action: "render"; queue: Recording[] } | { action: "apply" | "native" | "silent" };
type Preview = { resourceId: string; title: string };

const modeLabel = { native: "模型默认", fixed: "固定配音", silent: "静音" };

export function SegmentDialogueButton({ compact, ...props }: Props & { compact?: boolean }) {
    const [open, setOpen] = useState(false);
    const mode = props.segment.request.dialogueMode || "native";
    const title = mode === "native" ? "逐句配音" : modeLabel[mode];
    return (
        <>
            <Button
                size="small"
                type={compact ? "text" : "default"}
                className="justify-self-start"
                icon={mode === "silent" ? <VolumeX size={14} /> : <AudioLines size={14} />}
                onClick={() => setOpen(true)}
                aria-label={`第 ${props.segment.index + 1} 段逐句配音`}
            >
                {title}
            </Button>
            {open && <DialogueEditor {...props} onClose={() => setOpen(false)} />}
        </>
    );
}

function DialoguePlayer({ preview, close }: { preview: Preview; close: () => void }) {
    const src = useResourceMediaUrl(preview.resourceId, "playback");
    return (
        <div className="flex flex-wrap items-center gap-2 rounded-md bg-[var(--drama-sunken)] px-3 py-2 text-xs" role="group" aria-label="配音试听">
            <strong>{preview.title}</strong>
            {src ? <audio className="h-9 min-w-0 flex-1 basis-52" aria-label={preview.title} controls autoPlay src={src} /> : <span role="status">正在加载声音…</span>}
            <Button type="text" size="small" aria-label="关闭试听" icon={<X size={14} />} onClick={close} />
        </div>
    );
}

function DialogueEditor({ projectId, episodeId, segment, castById, busy, onClose }: Props & { onClose: () => void }) {
    const { message, modal } = App.useApp();
    const client = useQueryClient();
    const invalidate = useDramaInvalidate(projectId);
    const userId = useUserStore((state) => state.user?.id || "");
    const [drafts, setDrafts] = useState<Record<string, Draft>>({});
    const [preview, setPreview] = useState<Preview>();
    const [recording, setRecording] = useState("");
    const stop = useRef(false);
    const submitting = useRef(false);
    useEffect(
        () => () => {
            stop.current = true;
        },
        [],
    );

    const key = ["drama", projectId, "dialogue", episodeId, segment.id, userId] as const;
    const dialogue = useQuery({
        queryKey: key,
        queryFn: ({ signal }) => getSegmentDialogue(projectId, episodeId, segment.index, signal),
        refetchOnWindowFocus: false,
        refetchOnReconnect: false,
        retry: false,
        gcTime: 0,
    });
    const profiles = useQuery({ queryKey: voiceProfilesKey(userId), queryFn: ({ signal }) => listVoiceProfiles(signal), enabled: !!userId, staleTime: 60_000 });
    const state = dialogue.data;
    const lines = state?.lines || [];
    const options = [...castById.values()]
        .filter((cast) => cast.kind === "character" && !cast.parentId)
        .map((cast) => {
            const voice = profiles.data?.profiles.find((profile) => profile.id === cast.voiceProfileId);
            const saved = lines.find((line) => line.castId === cast.id && line.voiceProfileId && line.voiceProfileId === cast.voiceProfileId);
            const ready = voice ? voice.provider === "voicestudio" && voice.status === "active" : !!saved;
            return { value: cast.id, label: `${cast.name} · ${ready ? voice?.name || saved?.voiceName : "未绑定固定音色"}`, disabled: !ready };
        });
    const items = lines.map((line) => {
        const castId = drafts[line.shotId]?.castId ?? line.castId ?? "";
        const instruct = drafts[line.shotId]?.instruct ?? line.instruct ?? "";
        const dirty = castId !== (line.castId || "") || instruct.trim() !== (line.instruct || "");
        const canRender = options.some((item) => item.value === castId && !item.disabled);
        return { line, dirty, canRender, input: { shotId: line.shotId, castId, instruct } };
    });
    const dirty = items.some((item) => item.dirty);
    const queued = items.filter(({ line, dirty, canRender }) => canRender && (dirty || !line.resourceId)).map(({ input }) => input);
    const valid = items.filter(({ line, dirty }) => !dirty && line.resourceId && !line.issue && line.durationMs <= line.availableMs).length;
    const mismatch = !!state && state.segmentId !== segment.id;

    const change = useMutation({
        retry: false,
        mutationFn: async (operation: Action) => {
            if (!state || mismatch) throw new Error("分段已变化，请关闭后重新打开");
            let current = state;
            const save = async (input: SegmentDialogueChange) => {
                current = await updateSegmentDialogue(projectId, episodeId, segment.index, input);
                if (current.segmentId !== segment.id) throw new Error("分段已变化，请重新打开");
                client.setQueryData(key, current);
            };
            if (operation.action !== "render") {
                await save({ action: operation.action, segmentId: segment.id, expectedRevision: state.revision });
                return;
            }
            // 服务端每次返回新版本。逐句提交并立刻保存结果，中途失败后只需补录尚未完成的句子。
            for (const input of operation.queue) {
                if (stop.current) break;
                setRecording(input.shotId);
                await save({ action: "render", ...input, instruct: input.instruct.trim(), segmentId: segment.id, expectedRevision: current.revision });
                setDrafts((items) => {
                    const next = { ...items };
                    delete next[input.shotId];
                    return next;
                });
            }
        },
        onSuccess: (_, operation) => {
            if (operation.action !== "render") message.success(segment.videoResourceId ? "已保存本段声音，请重新生成视频" : "本段声音将在下次生成视频时使用");
        },
        onError: () => {
            void dialogue.refetch();
        },
        onSettled: async () => {
            setRecording("");
            await invalidate(episodeId);
            submitting.current = false;
        },
    });
    const generating = mediaBusy(segment.videoStatus) || segment.promptStatus === "queued" || segment.promptStatus === "running";
    const readOnly = busy || generating || change.isPending || dialogue.isFetching || dialogue.isError || mismatch;
    const submit = (operation: Action) => {
        if (readOnly || submitting.current || !state) return;
        submitting.current = true;
        stop.current = false;
        setPreview(undefined);
        change.mutate(operation);
    };
    const close = () => {
        if (submitting.current) return;
        if (!dirty) return onClose();
        modal.confirm({ title: "放弃还没录制的修改？", content: "已生成的试听和已应用的音轨都会保留。", okText: "放弃修改", cancelText: "继续调整", onOk: onClose });
    };
    const fixed = state?.mode === "fixed";
    const canApply = !!state?.canDrive && !state.issue && !!lines.length && valid === lines.length && (!fixed || state.trackDirty);
    const error = dialogue.error || change.error;

    return (
        <AppModal
            open
            centered
            title={`第 ${segment.index + 1} 段 · 逐句配音`}
            rootClassName="drama-root"
            width="min(720px, calc(100vw - 28px))"
            closable={!change.isPending}
            onCancel={close}
            footer={
                <div className="flex flex-wrap justify-end gap-2">
                    {state && state.mode !== "native" && (
                        <Button disabled={readOnly} onClick={() => submit({ action: "native" })}>
                            恢复模型默认
                        </Button>
                    )}
                    {state?.canDrive && (state.mode !== "silent" || state.trackDirty) && (
                        <Button disabled={readOnly} icon={<VolumeX size={14} />} onClick={() => submit({ action: "silent" })}>
                            {state.mode === "silent" ? "更新静音轨" : "本段静音"}
                        </Button>
                    )}
                    <span className="flex-1" />
                    <Button disabled={change.isPending} onClick={close}>
                        关闭
                    </Button>
                    <Button type="primary" disabled={readOnly || !canApply} loading={change.isPending && change.variables?.action === "apply"} onClick={() => submit({ action: "apply" })}>
                        {fixed ? "更新本段配音" : "应用本段配音"}
                    </Button>
                </div>
            }
        >
            <div className="grid min-w-0 gap-3 py-2 text-sm">
                {dialogue.isPending && <p role="status">正在读取台词和音色…</p>}
                {mismatch && (
                    <p className="text-destructive" role="alert">
                        分镜已重新拆分，请关闭后重新打开。
                    </p>
                )}
                {state && !mismatch && (
                    <>
                        <div className="flex flex-wrap items-center gap-2">
                            <span className="drama-sdx-chip is-accent">当前 · {modeLabel[state.mode]}</span>
                            {fixed && state.trackResourceId && (
                                <Button size="small" icon={<Headphones size={14} />} onClick={() => setPreview({ resourceId: state.trackResourceId, title: "已应用的整段配音" })}>
                                    试听已应用音轨
                                </Button>
                            )}
                            <span className="flex-1" />
                            <span className="text-xs text-muted-foreground" role="status">
                                {valid} / {lines.length} 句就绪
                            </span>
                            {lines.length > 1 && (
                                <Button size="small" disabled={readOnly || !queued.length} onClick={() => submit({ action: "render", queue: queued })}>
                                    依次合成待录句{queued.length ? `（${queued.length}）` : ""}
                                </Button>
                            )}
                        </div>
                        <p className="text-xs leading-relaxed text-muted-foreground">
                            {fixed && state.trackDirty
                                ? "分镜、选角或试听有变化，已应用的音轨仍然保留。确认后请更新本段配音。"
                                : state.mode === "silent" && state.trackDirty
                                  ? "分镜已变更，请更新静音轨。"
                                  : "先用 VoiceStudio 逐句合成并试听，应用后再生成本段视频。重录单句不会替换已应用的音轨。"}
                            {segment.videoResourceId && " 变更声音后，现有视频保留供对照，需重新生成才能听到变化。"}
                        </p>
                        {state.issue ? (
                            <p className="text-destructive" role="alert">
                                {state.issue}
                            </p>
                        ) : (
                            !state.canDrive && <p className="text-xs text-muted-foreground">可单独试听。仅本机 h3-action 支持将成品配音或静音用于视频。</p>
                        )}
                        {(segment.durationMs > 5000 || segment.request.seconds > 5) && (
                            <p className="text-xs leading-relaxed text-muted-foreground">
                                本段共 {(segment.durationMs / 1000).toFixed(1)} 秒。用本机 H3 配音时，在「分镜规则 → 剧情段」选择固定 4 秒或模型支持的 5 秒档。已有分镜可逐镜编辑时长，建议将对白控制在 4 秒内。
                            </p>
                        )}
                        {generating && <p role="status">本段正在排队或生成中，完成后可调整配音。</p>}
                        {profiles.isError && (
                            <p role="alert">
                                声音库读取失败，暂时只能使用本段已确认的角色。
                                <Button type="link" size="small" onClick={() => void profiles.refetch()}>
                                    重新读取声音库
                                </Button>
                            </p>
                        )}
                        {items.some((item) => !item.canRender) && <p className="text-xs text-muted-foreground">请为未匹配的台词选择说话人。没有可用音色时，先在角色设定中为角色本体绑定 VoiceStudio 音色。</p>}
                        {!lines.length && <p className="text-muted-foreground">本段没有对白。可在分镜中添加台词，或选择本段静音。</p>}
                        <div className="thin-scrollbar grid max-h-[44dvh] min-w-0 gap-2 overflow-y-auto">
                            {items.map(({ line, input, dirty, canRender }) => {
                                const shot = `镜 ${line.position + 1}`;
                                const edit = (patch: Partial<Draft>) => setDrafts((all) => ({ ...all, [line.shotId]: { ...input, ...patch } }));
                                return (
                                    <section key={line.shotId} className="grid min-w-0 gap-2 rounded-lg border border-[var(--drama-line)] p-3" aria-label={shot}>
                                        <div className="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
                                            <span className="drama-sdx-chip">{shot}</span>
                                            <strong className="text-foreground">{line.speaker || "未标注说话人"}</strong>
                                            <span className="flex-1" />
                                            <span className="tabular-nums">
                                                {dirty ? "修改待录" : line.resourceId ? `录音 ${(line.durationMs / 1000).toFixed(2)} 秒` : "待录制"} · 可用 {(line.availableMs / 1000).toFixed(2)} 秒
                                            </span>
                                        </div>
                                        <p className="whitespace-pre-wrap break-words">{line.text}</p>
                                        <div className="flex flex-wrap items-center gap-2">
                                            <Select
                                                className="min-w-0 flex-1 basis-44"
                                                aria-label={`${shot} 说话人`}
                                                placeholder="选择说话人"
                                                value={input.castId || undefined}
                                                disabled={readOnly}
                                                options={options}
                                                onChange={(castId) => edit({ castId })}
                                            />
                                            <Input
                                                className="min-w-0 flex-1 basis-52"
                                                aria-label={`${shot} 演绎指导`}
                                                maxLength={200}
                                                allowClear
                                                disabled={readOnly}
                                                placeholder="情绪（可选），如疑惑、焦急或平静"
                                                value={input.instruct}
                                                onChange={(event) => edit({ instruct: event.target.value })}
                                            />
                                        </div>
                                        <div className="flex flex-wrap items-center gap-2">
                                            <span className="min-w-0 flex-1 text-xs text-muted-foreground">{dirty ? "合成后保存此句的选角和语气" : line.issue ? <span className="text-destructive">{line.issue}</span> : line.voiceName}</span>
                                            {line.resourceId && (
                                                <Button size="small" icon={<Headphones size={14} />} onClick={() => setPreview({ resourceId: line.resourceId, title: `${shot} · ${line.voiceName || line.speaker}` })}>
                                                    {dirty ? "试听上次录音" : "试听"}
                                                </Button>
                                            )}
                                            <Button size="small" icon={<Mic size={14} />} loading={recording === line.shotId} disabled={readOnly || !canRender} onClick={() => submit({ action: "render", queue: [input] })}>
                                                {line.resourceId ? "重录本句" : "合成本句"}
                                            </Button>
                                        </div>
                                    </section>
                                );
                            })}
                        </div>
                        {preview && <DialoguePlayer key={preview.resourceId} preview={preview} close={() => setPreview(undefined)} />}
                    </>
                )}
                {error && (
                    <div role="alert" className="flex flex-wrap items-center gap-2 text-destructive">
                        <span className="min-w-0 flex-1">{error.message}</span>
                        <Button
                            size="small"
                            disabled={change.isPending || dialogue.isFetching}
                            onClick={() => {
                                change.reset();
                                void dialogue.refetch();
                            }}
                        >
                            重新读取
                        </Button>
                    </div>
                )}
            </div>
        </AppModal>
    );
}
