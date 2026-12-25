import { expect, test } from "bun:test";

import { workspacePageTitleKey } from "../src/lib/workspace-page-title";
import { defaultFeatureAvailability } from "../src/stores/use-user-store";

test("new workbench entries stay closed until the backend explicitly opens them", () => {
    expect(defaultFeatureAvailability.imageWorkbenchEnabled).toBe(false);
    expect(defaultFeatureAvailability.videoWorkbenchEnabled).toBe(false);
    expect(defaultFeatureAvailability.audioWorkbenchEnabled).toBe(false);
    expect(defaultFeatureAvailability.teamsEnabled).toBe(false);
});

test("the audio workbench uses its own localized workspace title", () => {
    expect(workspacePageTitleKey("/toolbox/audio")).toBe("nav.pageTitles.toolboxAudio");
});
