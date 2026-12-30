import { expect, test } from "bun:test";
import { resolve } from "node:path";
import { canPublishVoice, validVoiceSample } from "@/lib/voice-studio";

test("音色发布仅接受有效样本、完整名称和逐字稿以及用户明确授权", () => {
    const complete = { name: "徐牧青年", refText: "等天亮咱们去城北。", channelId: "local", hasSample: true, confirmed: true };
    expect(canPublishVoice(complete)).toBe(true);
    for (const invalid of [{ name: "  " }, { name: "字".repeat(81) }, { refText: "  " }, { refText: "字".repeat(1001) }, { channelId: "" }, { hasSample: false }, { confirmed: false }]) {
        expect(canPublishVoice({ ...complete, ...invalid })).toBe(false);
    }
    expect(validVoiceSample({ type: "audio/x-wav", size: 1024 })).toBe(true);
    expect(validVoiceSample({ type: "audio/mpeg", size: 1024 })).toBe(false);
    expect(validVoiceSample({ type: "audio/mpeg", name: "wrong.wav", size: 1024 })).toBe(false);
    expect(validVoiceSample({ type: "", name: "take.wav", size: 1024 })).toBe(true);
    expect(validVoiceSample({ type: "audio/wav", size: 0 })).toBe(false);
    expect(validVoiceSample({ type: "audio/wav", size: 24 * 1024 * 1024 + 1 })).toBe(false);
});

test("声音资产从查询、试听到角色绑定的交互", () => {
    const result = Bun.spawnSync([process.execPath, "test", "./test/fixtures/voice-library.harness.tsx"], { cwd: resolve(import.meta.dir, ".."), timeout: 60000 });
    const output = new TextDecoder().decode(result.stdout) + new TextDecoder().decode(result.stderr);
    expect(result.exitCode, output).toBe(0);
    expect(output).toContain("6 pass");
}, 60000);
