// Tests that member rows offer only the changes the viewer may make.

import { afterEach, describe, it } from "node:test";
import { cleanup, render, screen } from "@solidjs/testing-library";
import { expect } from "@tests/expect";
import { I18nProvider } from "../../i18n";
import MembersTable from "./MembersTable";

afterEach(cleanup);

const roles = [
  { value: "org:owner", label: "Owner" },
  { value: "org:admin", label: "Admin" },
  { value: "org:member", label: "Member" },
] as const;

describe("MembersTable", () => {
  it("shows unmanaged rows as text and offers only assignable roles", async () => {
    render(() => (
      <I18nProvider>
        <MembersTable
          members={[
            { id: "owner", name: "Olive", email: "olive@example.test", org_role: "org:owner" },
            { id: "member", name: "Max", email: "max@example.test", org_role: "org:member" },
          ]}
          currentUserId="admin"
          roleOptions={roles}
          canManage={(member) => member.org_role !== "org:owner"}
          canAssign={(role) => role !== "org:owner"}
          roleField="org_role"
          onUpdateRole={() => undefined}
          onRemove={() => undefined}
        />
      </I18nProvider>
    ));
    const select = await screen.findByRole("combobox", { name: "Role: Max" });
    expect(screen.queryByRole("combobox", { name: /Olive/ })).toBeNull();
    expect(screen.getByText("Owner")).toBeVisible();
    expect([...select.querySelectorAll("option")].map((option) => option.textContent)).toEqual(["Admin", "Member"]);
    expect(screen.getAllByRole("button", { name: "Remove" })).toHaveLength(1);
  });
});
