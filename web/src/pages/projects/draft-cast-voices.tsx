import { useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { App, Button } from "antd";
import { AudioLines } from "lucide-react";

import { VoiceLibraryButton } from "@/components/assets/voice-library";
import { AppModal } from "@/components/ui/product/app-modal";
import { dramaKeys } from "@/lib/drama/drama-query-keys";
import { workspaceTeamId } from "@/lib/workspace-routes";
import { listDramaCast, setDramaCastVoice, type DramaCast } from "@/services/api/drama";
import { listVoiceProfiles } from "@/services/api/projects";
import { voiceProfilesKey } from "@/services/api/voice-studio";
import { useUserStore } from "@/stores/use-user-store";
import { CastVoicePreview } from "./studio/cast-voice";

export default function DraftCastVoices({ projectId }: { projectId: string }) {
    const { message } = App.useApp();
    const client = useQueryClient();
    const userId = useUserStore((state) => state.user?.id || "");
    const [open, setOpen] = useState(false);
    const enabled = Boolean(userId && projectId && !workspaceTeamId);
    const queryKey = [...dramaKeys.cast(projectId), "draft", userId] as const;
    const cast = useQuery({ queryKey, queryFn: ({ signal }) => listDramaCast(projectId, signal), enabled, gcTime: 0 });
    const profiles = useQuery({ queryKey: voiceProfilesKey(userId), queryFn: ({ signal }) => listVoiceProfiles(signal), enabled: enabled && open });
    const characters = cast.data?.cast.filter((item) => item.kind === "character" && !item.parentId) || [];
    const bound = characters.filter((item) => item.voiceSampleResourceId).length;
    if (!enabled || !bound) return null;

    // 换绑只更新本剧角色，保留创建表单中尚未保存的编辑。
    const bind = async (character: DramaCast, voiceProfileId: string) => {
        const result = await setDramaCastVoice(projectId, character.id, { voiceProfileId, restyleSegments: false });
        client.setQueryData(queryKey, (old: typeof cast.data) => old && { cast: old.cast.map((item) => (item.id === character.id ? result.cast : item)) });
        await client.invalidateQueries({ queryKey });
        message.success(`已更新${character.name}的声音`);
    };
    const names = new Map(profiles.data?.profiles.map((profile) => [profile.id, profile.name]));
    return (
        <>
            <Button size="small" icon={<AudioLines size={14} />} onClick={() => setOpen(true)}>
                角色配音 · {bound}
            </Button>
            {open && (
                <AppModal open centered rootClassName="drama-root" width={620} title="角色配音" footer={null} onCancel={() => setOpen(false)}>
                    <p className="mb-2 text-xs leading-5 text-muted-foreground">同一角色的所有造型共用声音。在「声音资产」里更换后立即保存，仅对本剧生效。</p>
                    <ul className="thin-scrollbar max-h-[62dvh] divide-y divide-border overflow-y-auto px-1">
                        {characters.map((item) => (
                            <li key={item.id} className="grid min-w-0 gap-2 py-3">
                                <div className="flex flex-wrap items-center justify-between gap-2">
                                    <strong className="min-w-0 break-all">{item.name}</strong>
                                    <div className="flex flex-wrap items-center gap-3">
                                        <CastVoicePreview resourceId={item.voiceSampleResourceId} name={item.name} />
                                        <VoiceLibraryButton size="small" character={item.name} currentId={item.voiceProfileId} onPick={(profile) => bind(item, profile.id)} />
                                    </div>
                                </div>
                                {item.voiceProfileId && names.has(item.voiceProfileId) && <div className="break-all text-xs">{names.get(item.voiceProfileId)}</div>}
                                {item.voiceInstructions && <p className="break-words text-sm leading-6 text-muted-foreground">{item.voiceInstructions}</p>}
                            </li>
                        ))}
                    </ul>
                </AppModal>
            )}
        </>
    );
}
