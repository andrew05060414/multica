// External AI members (assistants outside Multica that sign in with their own
// member account) are assigned like members but listed in their own group,
// after the human members and before the agents.
import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { I18nProvider } from "@multica/core/i18n/react";
import enIssues from "../../../locales/en/issues.json";
import enMembers from "../../../locales/en/members.json";
import { useAssigneePicksStore } from "@multica/core/issues/stores/assignee-picks-store";
import { AssigneePicker } from "./assignee-picker";

const MEMBERS = [
  { user_id: "user-1", name: "Ada Lovelace", role: "member", kind: "human" },
  { user_id: "user-2", name: "Dot Zero", role: "member", kind: "external_ai" },
  // A server that predates member kinds sends none: human.
  { user_id: "user-3", name: "Grace Hopper", role: "member" },
];
const AGENTS = [{ id: "agent-1", name: "Builder", archived_at: null, visibility: "workspace" }];

vi.mock("@tanstack/react-query", () => ({
  useQuery: ({ queryKey }: { queryKey: string[] }) => {
    if (queryKey[0] === "members") return { data: MEMBERS };
    if (queryKey[0] === "agents") return { data: AGENTS };
    return { data: [] };
  },
}));
vi.mock("@multica/core/hooks", () => ({ useWorkspaceId: () => "workspace-1" }));
vi.mock("@multica/core/auth", () => ({ useAuthStore: () => ({ id: "user-1" }) }));
vi.mock("@multica/core/agents", () => ({ isAgentRuntimeBound: () => true }));
vi.mock("@multica/core/permissions", () => ({
  canAssignAgentToIssue: () => ({ allowed: true }),
}));
vi.mock("@multica/core/workspace/hooks", () => ({
  useActorName: () => ({ getActorName: () => "Dot Zero" }),
}));
vi.mock("@multica/core/workspace/queries", () => ({
  memberListOptions: () => ({ queryKey: ["members"] }),
  agentListOptions: () => ({ queryKey: ["agents"] }),
  squadListOptions: () => ({ queryKey: ["squads"] }),
}));
vi.mock("../../../common/actor-avatar", () => ({
  ActorAvatar: () => <span data-testid="actor-avatar" />,
}));

const resources = { en: { issues: enIssues, members: enMembers } };

describe("AssigneePicker external AI group", () => {
  beforeEach(() => {
    useAssigneePicksStore.setState({ byScope: {} });
  });

  it("lists external AI members in their own group between Members and Agents", () => {
    render(
      <I18nProvider locale="en" resources={resources}>
        <AssigneePicker assigneeType={null} assigneeId={null} onUpdate={() => {}} open onOpenChange={() => {}} />
      </I18nProvider>,
    );

    const members = screen.getByText("Members");
    const external = screen.getByText("External AI");
    const agents = screen.getByText("Agents");
    const follows = (a: Node, b: Node) =>
      Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);
    expect(follows(members, external)).toBe(true);
    expect(follows(external, agents)).toBe(true);

    const memberRows = Array.from(
      (members.parentElement as HTMLElement).querySelectorAll("[data-picker-item]"),
    ).map((el) => el.textContent);
    expect(memberRows).toEqual(["Ada Lovelace", "Grace Hopper"]);
    const externalRows = Array.from(
      (external.parentElement as HTMLElement).querySelectorAll("[data-picker-item]"),
    ).map((el) => el.textContent);
    expect(externalRows).toEqual(["Dot Zero"]);
  });

  it("assigns an external AI as a member", async () => {
    const onUpdate = vi.fn();
    render(
      <I18nProvider locale="en" resources={resources}>
        <AssigneePicker assigneeType={null} assigneeId={null} onUpdate={onUpdate} open onOpenChange={() => {}} />
      </I18nProvider>,
    );

    await userEvent.setup().click(screen.getByText("Dot Zero"));
    expect(onUpdate).toHaveBeenCalledWith({ assignee_type: "member", assignee_id: "user-2" });
  });

  it("labels an external AI assignee on the trigger", () => {
    render(
      <I18nProvider locale="en" resources={resources}>
        <AssigneePicker assigneeType="member" assigneeId="user-2" onUpdate={() => {}} />
      </I18nProvider>,
    );

    expect(screen.getByText("Dot Zero")).toBeInTheDocument();
    expect(screen.getByText("External AI")).toBeInTheDocument();
  });
});
