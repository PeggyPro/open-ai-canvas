import { App, Button } from "antd";
import { AlertCircle, Bug, Copy, Maximize2, RefreshCw, RotateCcw, X } from "lucide-react";
import { useState } from "react";
import { useTranslation } from "react-i18next";

import { MediaPreview } from "@/components/media-preview";
import { AppModal } from "@/components/ui/product/app-modal";
import { RelativeTime } from "@/components/ui/product/relative-time";
import { currentLocale, translate } from "@/i18n";
import { generationErrorMessage } from "@/lib/generation-error";
import { formatTaskKind, generationTaskShowsProgress, generationTaskStageLabel, generationTaskStatusLabel, mediaDeliverySummary } from "@/lib/generation-task-display";
import { progressFillStyle } from "@/lib/progress-fill";
import { resolveResourceAccessURL, resourceFileUrl, resourceIdFromStorageKey } from "@/services/api/resources";
import { canQueryFailedVideoProviderTask, formatTaskLog, type GenerationTask, type TaskLog } from "@/services/api/task-center";
import { isTaskActive, isTaskFailed, isTaskRetryBlocked, providerCancelStatusLabel, taskAttentionReason, TaskBilling, taskKindIcon, taskMediaKind, TaskStatusPill, taskTone } from "./task-shared";

type TaskDetailModalProps = {
    task: GenerationTask | null;
    loading: boolean;
    logs: TaskLog[];
    logsLoading: boolean;
    actingId: string;
    canvasName: string;
    modelName: string;
    creditsEnabled: boolean;
    onClose: () => void;
    onRetry: (task: GenerationTask) => void;
    onQueryProvider: (task: GenerationTask) => void;
    onExportDiagnostics: (task: GenerationTask) => void;
    onPreviewMedia: (media: { url: string; kind: "image" | "video"; title: string }) => void;
};

/**
 * 任务详情弹窗：左侧是结果、提示词和运行日志，右侧是任务信息、参数和原始结果；操作集中在底栏。
 * 打开时先用列表里的摘要渲染，详情和日志到达后原位替换。
 */
export function TaskDetailModal({ task, loading, logs, logsLoading, actingId, canvasName, modelName, creditsEnabled, onClose, onRetry, onQueryProvider, onExportDiagnostics, onPreviewMedia }: TaskDetailModalProps) {
    const { t } = useTranslation();
    const { message } = App.useApp();
    const copyText = async (value: string) => {
        try {
            await navigator.clipboard.writeText(value);
            message.success(t("library.tasks.detail.copied"));
        } catch {
            message.error(t("library.tasks.detail.copyFailed"));
        }
    };

    return (
        <AppModal open={Boolean(task)} onCancel={onClose} footer={null} title={null} closable={false} centered width="min(1080px, calc(100vw - 32px))" rootClassName="task-detail-modal-root" flush>
            {task ? (
                <TaskDetailContent
                    key={task.id}
                    task={task}
                    loading={loading}
                    logs={logs}
                    logsLoading={logsLoading}
                    acting={actingId === task.id}
                    canvasName={canvasName}
                    modelName={modelName}
                    creditsEnabled={creditsEnabled}
                    onClose={onClose}
                    onRetry={() => onRetry(task)}
                    onQueryProvider={() => onQueryProvider(task)}
                    onExportDiagnostics={() => onExportDiagnostics(task)}
                    onPreviewMedia={onPreviewMedia}
                    onCopy={(value) => void copyText(value)}
                />
            ) : null}
        </AppModal>
    );
}

function TaskDetailContent({
    task,
    loading,
    logs,
    logsLoading,
    acting,
    canvasName,
    modelName,
    creditsEnabled,
    onClose,
    onRetry,
    onQueryProvider,
    onExportDiagnostics,
    onPreviewMedia,
    onCopy,
}: Omit<TaskDetailModalProps, "task" | "actingId" | "onRetry" | "onQueryProvider" | "onExportDiagnostics"> & {
    task: GenerationTask;
    acting: boolean;
    onRetry: () => void;
    onQueryProvider: () => void;
    onExportDiagnostics: () => void;
    onCopy: (value: string) => void;
}) {
    const { t } = useTranslation();
    const KindIcon = taskKindIcon(task);
    const active = isTaskActive(task);
    const failed = isTaskFailed(task);
    const retryBlocked = isTaskRetryBlocked(task);
    const stageLabel = generationTaskStageLabel(task);
    const mediaUrls = resultMediaUrls(task);
    const title = task.prompt || t("library.tasks.row.untitled");
    const parameters = taskParameterFields(task.inputJson);
    const facts: Array<{ label: string; value: string }> = [
        { label: t("library.tasks.detail.status"), value: generationTaskStatusLabel(task) },
        ...(task.mediaStage ? [{ label: t("library.tasks.detail.delivery"), value: mediaDeliverySummary(task.status, task.mediaStage) }] : []),
        { label: t("library.tasks.detail.canvas"), value: canvasName },
        { label: t("library.tasks.detail.kind"), value: formatTaskKind(task) },
        { label: t("library.tasks.detail.model"), value: modelName },
        { label: t("library.tasks.detail.attempts"), value: t("library.tasks.detail.attemptValue", { count: task.attempts || 1 }) },
        { label: t("library.tasks.detail.createdAt"), value: formatDate(task.createdAt) },
        { label: t("library.tasks.detail.startedAt"), value: formatDate(task.startedAt) },
        { label: t("library.tasks.detail.completedAt"), value: formatDate(task.completedAt) },
        { label: t("library.tasks.detail.duration"), value: formatTaskDuration(task) },
        ...(task.providerCancelStatus ? [{ label: t("library.tasks.detail.providerCancel"), value: providerCancelStatusLabel(task) }] : []),
        ...(task.providerCancelRequestedAt ? [{ label: t("library.tasks.detail.cancelRequestedAt"), value: formatDate(task.providerCancelRequestedAt) }] : []),
    ];

    return (
        <div className="task-detail" data-tone={taskTone(task)}>
            <header className="task-detail-header">
                <span className="task-detail-icon" aria-hidden="true">
                    <KindIcon />
                </span>
                <div className="task-detail-heading">
                    <h2 title={title}>{title}</h2>
                    <div className="task-detail-sub">
                        <TaskStatusPill task={task} />
                        <span>{formatTaskKind(task)}</span>
                        <span>{modelName}</span>
                        <RelativeTime value={task.createdAt} />
                    </div>
                </div>
                <button type="button" className="task-detail-close" aria-label={t("common.close")} onClick={onClose}>
                    <X />
                </button>
            </header>

            <div className="task-detail-body">
                <div className="task-detail-main">
                    {failed ? (
                        <div className="task-detail-alert" role="alert">
                            <AlertCircle aria-hidden="true" />
                            <div>
                                <strong>{t("library.tasks.detail.failedReason")}</strong>
                                <p>{task.error ? generationErrorMessage(task.error) : taskAttentionReason(task)}</p>
                            </div>
                        </div>
                    ) : null}

                    {active ? (
                        <div className="task-detail-progress" role="progressbar" aria-label={stageLabel} aria-valuemin={0} aria-valuemax={100} aria-valuenow={task.progress || 0}>
                            <span>
                                <span>{stageLabel}</span>
                                {generationTaskShowsProgress(task) ? <strong>{task.progress || 0}%</strong> : null}
                            </span>
                            <i>
                                <b style={progressFillStyle(generationTaskShowsProgress(task) ? task.progress || 0 : 0)} />
                            </i>
                        </div>
                    ) : null}

                    {mediaUrls.length ? (
                        <section className="task-detail-section">
                            <h3>{t("library.tasks.detail.generated")}</h3>
                            <TaskResultGallery urls={mediaUrls} title={title} onPreview={onPreviewMedia} />
                        </section>
                    ) : task.status === "succeeded" && /image|video/.test(task.type) ? (
                        <section className="task-detail-section">
                            <h3>{t("library.tasks.detail.generated")}</h3>
                            <div className="task-detail-empty">{t("library.tasks.detail.noMedia")}</div>
                        </section>
                    ) : null}

                    <section className="task-detail-section">
                        <div className="task-detail-section-head">
                            <h3>{t("library.tasks.detail.prompt")}</h3>
                            {task.prompt ? (
                                <button type="button" className="task-detail-text-action" onClick={() => onCopy(task.prompt)}>
                                    <Copy aria-hidden="true" />
                                    {t("library.tasks.detail.copyPrompt")}
                                </button>
                            ) : null}
                        </div>
                        <p className="task-detail-prompt">{loading && !task.prompt ? t("library.tasks.detail.loading") : task.prompt || t("library.tasks.detail.none")}</p>
                    </section>

                    <section className="task-detail-section">
                        <h3>{t("library.tasks.detail.logs")}</h3>
                        {logsLoading ? (
                            <div className="task-detail-empty">{t("library.tasks.detail.logsLoading")}</div>
                        ) : logs.length ? (
                            <ol className="task-detail-logs">
                                {logs.map((log, index) => (
                                    <li key={`${log.createdAt}-${index}`} data-level={log.level}>
                                        <time dateTime={log.createdAt}>{formatLogTime(log.createdAt)}</time>
                                        <span className="task-detail-log-level">{log.level.toUpperCase()}</span>
                                        <span className="task-detail-log-message">{formatTaskLog(log)}</span>
                                    </li>
                                ))}
                            </ol>
                        ) : (
                            <div className="task-detail-empty">{t("library.tasks.detail.noLogs")}</div>
                        )}
                    </section>
                </div>

                <aside className="task-detail-side">
                    <section className="task-detail-section">
                        <h3>{t("library.tasks.detail.info")}</h3>
                        <dl className="task-detail-facts">
                            {facts.map((fact) => (
                                <div key={fact.label}>
                                    <dt>{fact.label}</dt>
                                    <dd title={fact.value}>{fact.value}</dd>
                                </div>
                            ))}
                            {creditsEnabled && task.billing ? (
                                <div>
                                    <dt>{t("library.tasks.detail.billing")}</dt>
                                    <dd>
                                        <TaskBilling billing={task.billing} />
                                    </dd>
                                </div>
                            ) : null}
                        </dl>
                    </section>

                    <section className="task-detail-section">
                        <h3>{t("library.tasks.params.title")}</h3>
                        {loading && !task.inputJson ? (
                            <div className="task-detail-empty">{t("library.tasks.detail.loading")}</div>
                        ) : parameters.length ? (
                            <dl className="task-detail-facts">
                                {parameters.map((field) => (
                                    <div key={field.label}>
                                        <dt>{field.label}</dt>
                                        <dd className="is-wrap">{field.value}</dd>
                                    </div>
                                ))}
                            </dl>
                        ) : (
                            <div className="task-detail-empty">{t("library.tasks.params.empty")}</div>
                        )}
                    </section>

                    <details className="task-detail-raw">
                        <summary>{t("library.tasks.detail.result")}</summary>
                        <pre>{loading && !task.resultJson ? t("library.tasks.detail.loading") : formatTaskJson(task.resultJson)}</pre>
                    </details>
                </aside>
            </div>

            <footer className="task-detail-footer">
                <button type="button" className="task-detail-id" title={t("library.tasks.detail.taskId")} onClick={() => onCopy(task.id)}>
                    <span>{t("library.tasks.detail.taskId")}</span>
                    <code>{task.id}</code>
                    <Copy aria-hidden="true" />
                </button>
                <div className="task-detail-actions">
                    {failed ? (
                        <Button icon={<Bug className="size-4" />} onClick={onExportDiagnostics}>
                            {t("library.tasks.detail.exportDiagnostics")}
                        </Button>
                    ) : null}
                    {canQueryFailedVideoProviderTask(task) ? (
                        <Button icon={<RefreshCw className="size-4" />} loading={acting} onClick={onQueryProvider}>
                            {t("library.tasks.detail.queryProvider")}
                        </Button>
                    ) : null}
                    {task.canRecoverMedia ? (
                        <Button type="primary" icon={<RefreshCw className="size-4" />} loading={acting} onClick={onRetry}>
                            {t("library.tasks.row.retrySave")}
                        </Button>
                    ) : failed && !retryBlocked ? (
                        <Button type="primary" icon={<RotateCcw className="size-4" />} loading={acting} onClick={onRetry}>
                            {t("library.tasks.row.retryTask")}
                        </Button>
                    ) : null}
                    <Button onClick={onClose}>{t("common.close")}</Button>
                </div>
            </footer>
        </div>
    );
}

type ResultMedia = { url: string; kind: NonNullable<GenerationTask["previewKind"]> };

/** 图像和视频保留主预览及缩略图；音频单列播放，避免把播放器嵌入缩略图按钮。 */
function TaskResultGallery({ urls, title, onPreview }: { urls: ResultMedia[]; title: string; onPreview: TaskDetailModalProps["onPreviewMedia"] }) {
    const { t } = useTranslation();
    const [index, setIndex] = useState(0);
    const visuals = urls.filter(({ kind }) => kind !== "audio");
    const currentIndex = Math.min(index, visuals.length - 1);
    const current = visuals[currentIndex];
    return (
        <div className="task-detail-gallery">
            {urls.map(({ url, kind }, itemIndex) => {
                if (kind !== "audio" && url !== current?.url) return null;
                return (
                    <div key={url} className={kind === "audio" ? "w-full" : "task-detail-stage"}>
                        <MediaPreview
                            src={url}
                            kind={kind}
                            alt={t("library.tasks.detail.generatedItem", { index: itemIndex + 1 })}
                            controls={kind !== "image"}
                            className={kind === "audio" ? "w-full" : undefined}
                            fallbackClassName="task-detail-stage-unavailable"
                        />
                        {kind === "image" ? (
                            <button type="button" className="task-detail-zoom" aria-label={t("library.tasks.row.previewImage")} title={t("library.tasks.row.previewImage")} onClick={() => onPreview({ url, kind, title })}>
                                <Maximize2 aria-hidden="true" />
                            </button>
                        ) : null}
                    </div>
                );
            })}
            {visuals.length > 1 ? (
                <div className="task-detail-thumbs" role="group" aria-label={t("library.tasks.detail.generated")}>
                    {visuals.map(({ url, kind }, itemIndex) => (
                        <button key={url} type="button" aria-pressed={itemIndex === currentIndex} aria-label={t("library.tasks.detail.generatedItem", { index: itemIndex + 1 })} onClick={() => setIndex(itemIndex)}>
                            <MediaPreview src={url} kind={kind} loading="lazy" fallbackLabel={t("library.tasks.row.previewUnavailable")} />
                        </button>
                    ))}
                </div>
            ) : null}
        </div>
    );
}

function resultMediaUrls(task: GenerationTask) {
    const value = task.resultJson;
    let parsed: unknown;
    try {
        parsed = value ? JSON.parse(value) : undefined;
    } catch {
        parsed = value;
    }
    const urls = new Map<string, ResultMedia>();
    const visit = (item: unknown, key = "", audio = false) => {
        if (urls.size >= 12) return;
        if (typeof item === "string") {
            const isAudio = /^data:audio\//i.test(item) || /\.(mp3|wav|ogg|opus|aac|flac|m4a)(?:$|[?#])/i.test(item);
            const isInlineMedia = /^data:(image|video)\//i.test(item);
            const isMediaPath = /\.(png|jpe?g|webp|gif|avif|mp4|webm|mov)(?:$|\?)/i.test(item);
            const isNamedMediaUrl = /^(https?:|blob:|\/api\/resources\/)/.test(item) && /(url|image|video|audio|result|output|media)/i.test(key);
            if (!isAudio && !isInlineMedia && !isMediaPath && !isNamedMediaUrl) return;
            const url = resolveResourceAccessURL(item);
            const kind = isAudio || audio ? "audio" : isVideoResult(item, task.type) ? "video" : "image";
            if (!urls.has(url)) urls.set(url, { url, kind });
            return;
        }
        if (Array.isArray(item)) return item.forEach((value) => visit(value, key, audio));
        if (!item || typeof item !== "object") return;
        if (audio) {
            const output = asRecord(item);
            const id = resourceIdFromStorageKey(typeof output.storageKey === "string" ? output.storageKey : undefined) || (typeof output.resourceId === "string" ? output.resourceId.trim() : "");
            if (id) {
                const url = resourceFileUrl(id);
                urls.set(url, { url, kind: "audio" });
                return;
            }
        }
        Object.entries(item).forEach(([field, value]) => visit(value, field, audio || field === "audio"));
    };
    visit(parsed, "", taskMediaKind(task) === "audio");
    if (!urls.size && task.previewKind === "audio" && task.previewUrl) {
        const url = resolveResourceAccessURL(task.previewUrl);
        urls.set(url, { url, kind: "audio" });
    }
    return Array.from(urls.values());
}

function isVideoResult(value: string, taskType: string) {
    return value.startsWith("data:video/") || /\.(mp4|webm|mov)(?:$|\?)/i.test(value) || taskType.includes("video");
}

function formatDate(value?: string) {
    if (!value) return "-";
    const date = new Date(value);
    return Number.isNaN(date.getTime()) ? "-" : date.toLocaleString(currentLocale());
}

function formatLogTime(value: string) {
    const date = new Date(value);
    return Number.isNaN(date.getTime()) ? "-" : date.toLocaleString(currentLocale(), { month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit" });
}

function formatTaskDuration(task: GenerationTask) {
    if (!task.createdAt) return "-";
    const start = new Date(task.startedAt || task.createdAt).getTime();
    const end = task.completedAt ? new Date(task.completedAt).getTime() : isTaskActive(task) ? Date.now() : Number.NaN;
    if (!Number.isFinite(start) || !Number.isFinite(end) || end < start) return "-";
    const totalSeconds = Math.max(0, Math.floor((end - start) / 1000));
    const minutes = Math.floor(totalSeconds / 60);
    const seconds = totalSeconds % 60;
    return minutes ? translate("library.tasks.detail.durationMinutes", { minutes, seconds }) : translate("library.tasks.detail.durationSeconds", { seconds });
}

function taskParameterFields(inputJson?: string) {
    const input = parseTaskInput(inputJson);
    if (!input) return [];
    const config = asRecord(input.config);
    const fields: Array<{ label: string; value: string }> = [];
    const add = (label: string, value: unknown) => {
        const text = formatParameterValue(value);
        if (text) fields.push({ label, value: text });
    };

    add(translate("library.tasks.params.mode"), input.mode);
    add(translate("library.tasks.params.size"), config.size);
    add(translate("library.tasks.params.resolution"), config.vquality || config.quality);
    add(translate("library.tasks.params.duration"), config.videoSeconds === undefined ? undefined : translate("library.tasks.params.seconds", { seconds: config.videoSeconds }));
    add(translate("library.tasks.params.count"), config.count);
    add(translate("library.tasks.params.audio"), booleanParameter(config.videoGenerateAudio));
    add(translate("library.tasks.params.watermark"), booleanParameter(config.videoWatermark));
    add(translate("library.tasks.params.voice"), config.audioVoice);
    add(translate("library.tasks.params.audioFormat"), config.audioFormat);
    add(translate("library.tasks.params.audioSpeed"), config.audioSpeed);

    // 参考素材只在确实有输入时列出，避免一串「无」占满参数区。
    add(translate("library.tasks.params.referenceImages"), formatReferenceList(input.referenceImages, translate("library.tasks.params.imageItem")));
    add(translate("library.tasks.params.referenceVideos"), formatReferenceList(input.referenceVideos, translate("library.tasks.params.videoItem")));
    add(translate("library.tasks.params.referenceAudios"), formatReferenceList(input.referenceAudios, translate("library.tasks.params.audioItem")));
    add(translate("library.tasks.params.mask"), formatReferenceList(input.mask ? [input.mask] : [], translate("library.tasks.params.maskItem")));
    return fields;
}

function parseTaskInput(value?: string): Record<string, unknown> | null {
    if (!value) return null;
    try {
        const parsed: unknown = JSON.parse(value);
        return asRecord(parsed);
    } catch {
        return null;
    }
}

function asRecord(value: unknown): Record<string, unknown> {
    return value && typeof value === "object" && !Array.isArray(value) ? (value as Record<string, unknown>) : {};
}

function formatParameterValue(value: unknown) {
    if (value === undefined || value === null || value === "") return "";
    if (typeof value === "string") return value;
    if (typeof value === "number" || typeof value === "boolean") return String(value);
    return "";
}

function booleanParameter(value: unknown) {
    if (value === true || value === "true") return translate("library.tasks.params.yes");
    if (value === false || value === "false") return translate("library.tasks.params.no");
    return undefined;
}

function formatReferenceList(value: unknown, kind: string) {
    if (!Array.isArray(value) || !value.length) return undefined;
    return value
        .map((item, index) => {
            const reference = asRecord(item);
            const name = typeof reference.name === "string" && reference.name.trim() && !/^https?:|^data:|^blob:/i.test(reference.name) ? reference.name.trim() : translate("library.tasks.params.numberedItem", { kind, index: index + 1 });
            const dimensions = typeof reference.width === "number" && typeof reference.height === "number" ? `${reference.width}×${reference.height}` : "";
            const duration = typeof reference.durationMs === "number" && reference.durationMs > 0 ? `${Math.round(reference.durationMs / 100) / 10}s` : "";
            const details = [dimensions, duration].filter(Boolean).join(translate("library.tasks.params.detailSeparator"));
            return details ? translate("library.tasks.params.itemWithDetails", { name, details }) : name;
        })
        .join(translate("library.tasks.params.listSeparator"));
}

function formatTaskJson(value?: string) {
    if (!value) return translate("library.tasks.detail.none");
    try {
        return JSON.stringify(JSON.parse(value), null, 2);
    } catch {
        return value;
    }
}
