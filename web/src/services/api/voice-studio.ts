import { workspaceTeamId } from "@/lib/workspace-routes";
import type { VoiceProfile } from "./projects";
import { http } from "./request";

export const voiceProfilesKey = (userId: string) => ["voice-profiles", userId, workspaceTeamId] as const;

export type VoiceStudioBinding = {
    voiceProfileId: string;
    remoteId: string;
    status: "ready" | "missing" | "changed" | "unavailable";
};

export type VoiceStudioCatalog = {
    channelId: string;
    channelName: string;
    model: string;
    profiles: Array<{ id: string; name: string; kind: string; language: string; voiceProfileId?: string }>;
    bindings: VoiceStudioBinding[];
};

export function getVoiceStudioCatalog(signal?: AbortSignal) {
    return http.get<VoiceStudioCatalog>("/voice-studio/profiles", { signal, timeout: 60_000 });
}

export function importVoiceStudioProfile(input: { channelId: string; remoteId: string; name?: string }) {
    return http.post<VoiceProfile>("/voice-studio/import", input, { timeout: 90_000 });
}

export function publishVoiceStudioProfile(input: { channelId: string; sampleResourceId: string; name: string; refText: string; confirmed: true }) {
    return http.post<VoiceProfile>("/voice-studio/publish", input, { timeout: 120_000 });
}

export function speakVoiceStudioLine(input: { voiceProfileId: string; text: string; instruct?: string }) {
    return http.post<{ resourceId: string; durationMs: number }>("/voice-studio/speech", input, { timeout: 330_000 });
}
