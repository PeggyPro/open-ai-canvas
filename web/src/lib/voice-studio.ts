import type { VoiceProfile } from "@/services/api/projects";
import type { VoiceStudioCatalog } from "@/services/api/voice-studio";
import { audioFileExtension } from "./character-voice-formats";

export function voiceLibraryItems(profiles: VoiceProfile[], catalog?: VoiceStudioCatalog) {
    const bindings = new Map(catalog?.bindings?.map((binding) => [binding.voiceProfileId, binding]));
    return profiles
        .filter((profile) => profile.status === "active" && profile.sampleResourceId)
        .map((profile) => {
            const fixed = profile.provider === "voicestudio";
            const binding = fixed ? bindings.get(profile.id) : undefined;
            return { profile, binding, fixed, available: !fixed || binding?.status === "ready" };
        })
        .sort((a, b) => Number(b.fixed) - Number(a.fixed));
}

export function validVoiceSample(file: { name?: string; type: string; size: number }) {
    const mime = file.type?.split(";")[0].trim().toLowerCase();
    const extension = audioFileExtension(mime, !mime || mime === "application/octet-stream" ? file.name : undefined);
    return file.size > 0 && file.size <= 24 * 1024 * 1024 && extension === "wav";
}

export function canPublishVoice(input: { name: string; refText: string; hasSample: boolean; confirmed: boolean; channelId?: string }) {
    const { name, refText, hasSample, confirmed, channelId } = input;
    return Boolean(channelId?.trim() && hasSample && confirmed && name.trim() && name.trim().length <= 80 && refText.trim() && refText.trim().length <= 1000);
}
