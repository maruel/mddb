// Test support that builds API responses holding every field the generated clients validate.

import type {
  NodeResponse,
  OrganizationResponse,
  ResourceQuotas,
  UserResponse,
  WorkspaceResponse,
} from "@sdk/types.gen";

/** Returns quotas whose every limit is n. */
export function resourceQuotas(n: number): ResourceQuotas {
  return {
    max_pages: n,
    max_storage_bytes: n,
    max_records_per_table: n,
    max_asset_size_bytes: n,
    max_tables_per_workspace: n,
    max_columns_per_table: n,
  };
}

/** Returns a user with fields overriding the required ones. */
export function userResponse(fields: Partial<UserResponse> & Pick<UserResponse, "id">): UserResponse {
  return {
    email: `${fields.id}@example.com`,
    name: fields.id,
    settings: { theme: "system", language: "en" },
    created: new Date(1000),
    modified: new Date(1000),
    ...fields,
  };
}

/** Returns an organization named name. */
export function organizationResponse(id: string, name: string): OrganizationResponse {
  return {
    id,
    name,
    quotas: {
      ...resourceQuotas(-1),
      max_workspaces_per_org: -1,
      max_members_per_org: -1,
      max_members_per_workspace: -1,
      max_total_storage_bytes: -1,
    },
    settings: { default_workspace_quotas: resourceQuotas(-1) },
    member_count: 1,
    guest_count: 0,
    workspace_count: 0,
    created: new Date(1000),
    server_resource_limits: resourceQuotas(-1),
  };
}

/** Returns a workspace of organization named name. */
export function workspaceResponse(id: string, organizationId: string, name: string): WorkspaceResponse {
  return {
    id,
    organization_id: organizationId,
    name,
    quotas: resourceQuotas(-1),
    settings: { public_access: false, git_auto_push: false },
    member_count: 1,
    created: new Date(1000),
    parent_resource_limits: resourceQuotas(-1),
  };
}

/** Returns a node with fields overriding the required ones. */
export function nodeResponse(fields: Partial<NodeResponse> & Pick<NodeResponse, "id">): NodeResponse {
  return {
    title: fields.id,
    created: new Date(1000),
    modified: new Date(1000),
    has_page: true,
    has_table: false,
    ...fields,
  };
}
