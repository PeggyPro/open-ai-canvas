import { afterEach, expect, mock, spyOn, test } from "bun:test";
import { Window } from "happy-dom";
import type { VoiceProfile } from "@/services/api/projects";
import type { VoiceStudioCatalog } from "@/services/api/voice-studio";

const dom = new Window({ url: "http://localhost/assets" });
Object.assign(globalThis, {
    window: dom,
    document: dom.document,
    navigator: dom.navigator,
    HTMLElement: dom.HTMLElement,
    HTMLBodyElement: dom.HTMLBodyElement,
    HTMLHtmlElement: dom.HTMLHtmlElement,
    Element: dom.Element,
    Node: dom.Node,
    SVGElement: dom.SVGElement,
    ShadowRoot: dom.ShadowRoot,
    Event: dom.Event,
    MouseEvent: dom.MouseEvent,
    ResizeObserver: dom.ResizeObserver,
    MutationObserver: dom.MutationObserver,
    getComputedStyle: dom.getComputedStyle.bind(dom),
    IS_REACT_ACT_ENVIRONMENT: true,
});
const { act } = await import("react");
const { createRoot } = await import("react-dom/client");
const { App, ConfigProvider } = await import("antd");
const { QueryClient, QueryClientProvider } = await import("@tanstack/react-query");
const { VoiceLibraryButton } = await import("@/components/assets/voice-library");
const { useUserStore } = await import("@/stores/use-user-store");
const projects = await import("@/services/api/projects");
const studio = await import("@/services/api/voice-studio");
const resources = await import("@/services/api/resources");
const library = await import("@/services/user-data-sync");
const official = await import("@/services/api/official-assets");
const { i18n } = await import("@/i18n");
await i18n.changeLanguage("zh-CN");

const profile: VoiceProfile = { id: "local", name: "徐牧 v1", provider: "voicestudio", voiceKey: "test", language: "zh", timbre: "清朗", sampleResourceId: "wav", compatibleModels: ["indextts2"], status: "active" };
const catalog: VoiceStudioCatalog = {
    channelId: "test-channel",
    channelName: "VoiceStudio",
    model: "indextts2",
    profiles: [
        { id: "remote", name: "徐牧 v1", kind: "clone", language: "zh" },
        { id: "designed", name: "设计音色", kind: "design", language: "zh" },
    ],
    bindings: [{ voiceProfileId: profile.id, remoteId: "remote", status: "ready" }],
};
let root: ReturnType<typeof createRoot>;
let client: InstanceType<typeof QueryClient>;

afterEach(async () => {
    await act(async () => root.unmount());
    client.clear();
    mock.restore();
    document.body.replaceChildren();
});

async function settle() {
    await act(async () => {
        await Bun.sleep(25);
    });
}
function control(label: string, selector = "button") {
    const item = [...document.querySelectorAll<HTMLElement>(selector)].find((el) => el.textContent?.replace(/\s/g, "") === label);
    expect(item, document.body.textContent ?? "").toBeDefined();
    return item!;
}
async function click(label: string, selector = "button") {
    await act(async () => control(label, selector).click());
    await settle();
}
async function type(selector: string, text: string) {
    const input = document.querySelector(selector)!;
    await act(async () => {
        const prototype = input.tagName === "TEXTAREA" ? dom.HTMLTextAreaElement.prototype : dom.HTMLInputElement.prototype;
        Object.getOwnPropertyDescriptor(prototype, "value")!.set!.call(input, text);
        input.dispatchEvent(new dom.Event("input", { bubbles: true }));
    });
}
async function mount(admin = true, initial: VoiceProfile[] = [profile]) {
    const host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    client = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
    useUserStore.getState().setUser({ id: "sample-user", username: "sample-user", displayName: "Test", role: admin ? "admin" : "user", status: "active" });
    useUserStore.getState().setHydrated(true);
    const list = spyOn(projects, "listVoiceProfiles").mockResolvedValue({ profiles: initial });
    const fetchCatalog = spyOn(studio, "getVoiceStudioCatalog").mockResolvedValue(catalog);
    const save = spyOn(studio, "publishVoiceStudioProfile").mockResolvedValue(profile);
    const speak = spyOn(studio, "speakVoiceStudioLine").mockResolvedValue({ resourceId: "spoken", durationMs: 1000 });
    const add = spyOn(studio, "importVoiceStudioProfile").mockResolvedValue(profile);
    const upload = spyOn(resources, "uploadResourceFile").mockResolvedValue({ id: "uploaded" } as Awaited<ReturnType<typeof resources.uploadResourceFile>>);
    spyOn(resources, "getResourceAccess").mockResolvedValue({ url: "/preview.wav" } as Awaited<ReturnType<typeof resources.getResourceAccess>>);
    const bind = mock(() => {});
    await act(async () =>
        root.render(
            <ConfigProvider theme={{ token: { motion: false } }}>
                <QueryClientProvider client={client}>
                    <App>
                        <VoiceLibraryButton character="徐牧" onPick={bind} />
                    </App>
                </QueryClientProvider>
            </ConfigProvider>,
        ),
    );
    await click("声音资产");
    return { list, fetchCatalog, save, speak, add, upload, bind };
}

test("普通账号不读取共享档案，也不显示创建入口", async () => {
    const m = await mount(false, []);
    expect(m.fetchCatalog).not.toHaveBeenCalled();
    expect(document.body.textContent).not.toContain("新建固定音色");
    expect(document.body.textContent).toContain("还没有可用的声音档案");
});

test("按已验证 ID 试读，显式选择后才绑定角色", async () => {
    const m = await mount();
    expect(document.body.textContent).toContain("已核对");
    expect(document.body.textContent).toContain("试读台词 · IndexTTS 2.5");
    await type("textarea", "快跟我来。");
    await type('input[placeholder*="演绎指导"]', "压低声音");
    await click("生成试读");
    expect(m.speak.mock.calls[0][0]).toEqual({ voiceProfileId: "local", text: "快跟我来。", instruct: "压低声音" });
    expect(m.bind).not.toHaveBeenCalled();
    await click("绑定给徐牧");
    expect(m.bind).toHaveBeenCalledWith(profile);
    expect(m.save).not.toHaveBeenCalled();
});

test("供应商档案发生变化后仍可试听缓存，暂停配音和绑定", async () => {
    const m = await mount();
    m.fetchCatalog.mockResolvedValue({ ...catalog, bindings: [{ voiceProfileId: "local", remoteId: "remote", status: "changed" }] });
    await click("刷新");
    expect(document.body.textContent).toContain("远端声音已变化");
    expect(document.querySelector("audio")).not.toBeNull();
    expect(document.body.textContent).not.toContain("生成试读");
    expect((control("绑定给徐牧") as HTMLButtonElement).disabled).toBe(true);
});

test("只允许导入已固定的档案，导入不会更新选角", async () => {
    const m = await mount(true, []);
    await click("从VoiceStudio导入", "[role=tab]");
    expect(document.body.textContent).toContain("VoiceStudio · IndexTTS 2.5");
    expect(document.body.textContent).toContain("需先固定");
    m.list.mockResolvedValue({ profiles: [profile] });
    await click("导入");
    expect(m.add).toHaveBeenCalledWith({ channelId: "test-channel", remoteId: "remote" });
    expect(document.body.textContent).toContain("已核对");
    expect(m.bind).not.toHaveBeenCalled();
    expect(m.save).not.toHaveBeenCalled();
});

test("创建新档案先核对逐字稿并取得授权，修改内容后再次确认", async () => {
    const m = await mount();
    await click("新建固定音色", "[role=tab]");
    const file = new File([new Uint8Array(300)], "x.wav", { type: "audio/wav" });
    const input = document.querySelector<HTMLInputElement>("input[type=file]")!;
    await act(async () => {
        Object.defineProperty(input, "files", { value: [file] });
        input.dispatchEvent(new dom.Event("change", { bubbles: true }));
    });
    await type('input[placeholder*="音色名称"]', "司虎 v1");
    await type("textarea", "前面有埋伏。");
    expect((control("确认创建并保存") as HTMLButtonElement).disabled).toBe(true);
    const consent = document.querySelector<HTMLInputElement>("input[type=checkbox]")!;
    await act(async () => consent.click());
    expect((control("确认创建并保存") as HTMLButtonElement).disabled).toBe(false);
    await type("textarea", "这里有埋伏。");
    expect(consent.checked).toBe(false);
    expect(m.save).not.toHaveBeenCalled();
    expect(m.upload).not.toHaveBeenCalled();
    await act(async () => consent.click());
    await click("确认创建并保存");
    expect(m.save).toHaveBeenCalledWith({ channelId: "test-channel", sampleResourceId: "uploaded", name: "司虎 v1", refText: "这里有埋伏。", confirmed: true });
});

test("已有音频资产改选后只提交最后选中的资源，无需重新上传", async () => {
    const m = await mount();
    const assets = ["first", "second"].map((id) => ({ id, title: id, kind: "audio" as const, tags: [], coverUrl: "", createdAt: "", updatedAt: "", data: { storageKey: "resource:" + id, mimeType: "audio/wav", url: "", bytes: 888 } }));
    spyOn(library, "loadAssetLibraryPage").mockResolvedValue({ assets, kindCounts: {}, categoryCounts: {}, folderCounts: {}, page: 1, pageSize: 40, total: 2, hasMore: false });
    spyOn(official, "fetchOfficialAssets").mockResolvedValue({ assets: [], categoryCounts: {}, page: 1, pageSize: 40, total: 0, hasMore: false } as Awaited<ReturnType<typeof official.fetchOfficialAssets>>);
    await click("新建固定音色", "[role=tab]");
    await click("从音频资产选择");
    for (const id of ["first", "second"]) {
        const target = document.querySelector<HTMLButtonElement>(`.asset-picker-card-action[title="${id}"]`);
        expect(target, document.body.textContent || "").not.toBeNull();
        await act(async () => target!.click());
    }
    await click("使用已选素材（1）");
    await type('input[placeholder*="音色名称"]', "徐牧 v2");
    await type("textarea", "这次换我来。");
    await act(async () => document.querySelector<HTMLInputElement>("input[type=checkbox]")!.click());
    await click("确认创建并保存");
    expect(m.upload).not.toHaveBeenCalled();
    expect(m.save.mock.calls[0][0].sampleResourceId).toBe("second");
});
