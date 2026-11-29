// Type definitions for internationalization (dictionaries and locales).

import type { VoiceMessages } from "@gomodedev/gomode/web/VoiceMessages";

// Supported locales
export type Locale = "en" | "fr" | "de" | "es";

// Dictionary structure - English is the source of truth
export interface Dictionary {
  common: {
    loading: string;
    save: string;
    saving: string;
    saved: string;
    cancel: string;
    delete: string;
    close: string;
    back: string;
    confirm: string;
    actions: string;
    invite: string;
    push: string;
    remove: string;
    creating: string;
    undo: string;
    redo: string;
  };

  app: {
    title: string;
    tagline: string;
    logout: string;
    workspace: string;
    newPage: string;
    newTable: string;
    settings: string;
    privacyPolicy: string;
    terms: string;
    myOrg: string;
    createSubPage: string;
    createSubTable: string;
    collapseSidebar: string;
    collapseNode: string;
    expandNode: string;
    breadcrumbs: string;
    moveNode: string;
    moveNodeHere: string;
    moveToRoot: string;
    otherWorkspaces: string;
    switchWorkspace: string;
    workspaceTree: string;
    keyboardShortcuts: string;
    keyboardShortcutsDescription: string;
    showKeyboardShortcuts: string;
    focusWorkspaceTree: string;
    moveThroughWorkspacePages: string;
    openFocusedWorkspacePage: string;
  };

  userMenu: {
    label: string;
    logout: string;
    profile: string;
  };

  profile: {
    title: string;
    myOrganizations: string;
    noOrganizations: string;
    adminSettings: string;
  };

  deviceLogin: {
    newCode: string;
    checkSignIn: string;
    throttled: string;
    approvalThrottled: string;
    audit: string;
    approvalAudit: string;
    session: string;
    delivery: string;
    approvalDelivery: string;
    approvalNetwork: string;
    changed: string;
    decided: string;
    login: string;
    ineligible: string;
    disabled: string;
    network: string;
    account: string;
    changeAccount: string;
    expires: string;
    sessions: string;
    signOutSession: string;
    sessionsError: string;

    start: string;
    starting: string;
    instructions: string;
    pending: string;
    approved: string;
    denied: string;
    expired: string;
    error: string;
    remaining: string;
    code: string;
    retry: string;
    checking: string;
    tooLong: string;
    approvalTitle: string;
    approve: string;
    warning: string;
    approvalApproved: string;
    approvalError: string;
    approvalExpired: string;
    device: string;
    address: string;
    requested: string;
  };

  auth: {
    logoutFailed: string;
    login: string;
    register: string;
    createAccount: string;
    loginTitle: string;
    email: string;
    password: string;
    name: string;
    pleaseWait: string;
    alreadyHaveAccount: string;
    dontHaveAccount: string;
    or: string;
    loginWithGoogle: string;
    loginWithMicrosoft: string;
    loginWithGitHub: string;
    invalidCredentials: string;
    invalidEmail: string;
    passwordRules: string;
    oauthErrors: {
      default: string;
      CONFLICT: string;
      EMAIL_IN_USE: string;
      EMAIL_NOT_VERIFIED: string;
      EXPIRED: string;
      INVALID_PROVIDER: string;
      OAUTH_ERROR: string;
      QUOTA_EXCEEDED: string;
    };
  };

  invitations: {
    organizationJoinedOnly: string;
    openWorkspace: string;
    organizationJoined: string;
    persistenceUncertain: string;
    accessCheckFailed: string;
    returnToInvitation: string;
    verifyWithProvider: string;
    providerLinkFailed: string;

    loadFailed: string;
    retry: string;
    recipient: string;
    recipientHint: string;
    anyoneWithLink: string;
    createLink: string;
    link: string;
    copyLink: string;
    revoke: string;
    copied: string;
    copyManually: string;
    expires: string;
    title: string;
    grantsRole: string;
    boundTo: string;
    bearerHint: string;
    unavailable: string;
    signedInAs: string;
    verifiedRecipientRequired: string;
    accept: string;
    changeAccount: string;
    manageAccount: string;
    failedToAccept: string;
    openFailed: string;
  };

  editor: {
    overlapNavigation: string;
    unresolvedOverlaps: string;
    previousOverlap: string;
    nextOverlap: string;
    changedPassages: string;

    previousRecovery: string;
    compareChanges: string;
    compareHelp: string;
    reviewRequired: string;
    yourDraft: string;
    latestSaved: string;
    acknowledgedBase: string;
    manualRecovery: string;
    independentChanges: string;
    overlapHelp: string;
    overlap: string;
    useDraft: string;
    useSaved: string;
    recoveredResult: string;
    recoveredBody: string;
    saveRecovered: string;
    loadLatest: string;
    recoveryWorking: string;
    compareFailed: string;
    draftChanged: string;
    recoveryRetry: string;
    saveConflict: string;
    asyncEditFailed: string;
    saveUnknown: string;
    copyDraft: string;
    reloadLatest: string;
    copyFailed: string;
    titlePlaceholder: string;
    contentPlaceholder: string;
    unsaved: string;
    history: string;
    hideHistory: string;
    versionHistory: string;
    noHistory: string;
    wysiwygMode: string;
    markdownMode: string;
    versionPreview: string;
    closePreview: string;
    deleteBlock: string;
    deleteBlocks: string;
    duplicateBlock: string;
    duplicateBlocks: string;
    indent: string;
    outdent: string;
    convertTo: string;
    paragraph: string;
    heading: string;
    bulletList: string;
    numberedList: string;
    taskList: string;
    blockquote: string;
    codeBlock: string;
    addIcon: string;
    addCover: string;
    changeIcon: string;
    changeCover: string;
    removeCover: string;
    removeIcon: string;
    iconPickerTitle: string;
    iconPickerEmoji: string;
    iconPickerIcons: string;
    iconPickerSearch: string;
    uploadCover: string;
  };

  recovery: {
    title: string;
    message: string;
    technicalDetails: string;
    retry: string;
    reload: string;
    copyDetails: string;
    copied: string;
    copyFailed: string;
  };

  welcome: {
    title: string;
    subtitle: string;
    createPage: string;
    createTable: string;
    welcomePageTitle: string;
    welcomePageContent: string;
  };

  onboarding: {
    noWorkspace: string;
    welcome: string;
    letsGetStarted: string;
    confirmWorkspaceName: string;
    workspaceName: string;
    workspaceNameHint: string;
    nextGitSync: string;
    advancedSyncTitle: string;
    advancedSyncHint: string;
    repoUrl: string;
    repoUrlPlaceholder: string;
    patLabel: string;
    patPlaceholder: string;
    skipForNow: string;
    setupAndFinish: string;
    defaultOrgName: string;
    defaultOrgNameFallback: string;
    defaultWorkspaceName: string;
    defaultWorkspaceNameFallback: string;
  };

  createOrg: {
    title: string;
    description: string;
    firstOrgTitle: string;
    firstOrgDescription: string;
    nameLabel: string;
    namePlaceholder: string;
    create: string;
  };

  createWorkspace: {
    created: string;
    title: string;
    description: string;
    firstWorkspaceTitle: string;
    firstWorkspaceDescription: string;
    nameLabel: string;
    namePlaceholder: string;
    create: string;
  };

  settings: {
    title: string;
    members: string;
    personal: string;
    workspace: string;
    workspaces: string;
    organizations: string;
    gitSync: string;
    // Members tab
    nameColumn: string;
    emailColumn: string;
    roleColumn: string;
    adminOnlyMembers: string;
    inviteNewMember: string;
    emailPlaceholder: string;
    pendingInvitations: string;
    // Personal tab
    personalSettings: string;
    theme: string;
    themeLight: string;
    themeDark: string;
    themeSystem: string;
    language: string;
    languageEn: string;
    languageFr: string;
    languageDe: string;
    languageEs: string;
    enableNotifications: string;
    saveChanges: string;
    // Linked accounts
    linkedAccounts: string;
    linkedAccountsHint: string;
    linkAccount: string;
    unlinkAccount: string;
    cannotUnlinkOnly: string;
    linked: string;
    notLinked: string;
    // Email change
    changeEmail: string;
    newEmail: string;
    currentPassword: string;
    emailVerified: string;
    emailNotVerified: string;
    // Password management
    addPassword: string;
    changePassword: string;
    addPasswordHint: string;
    changePasswordHint: string;
    newPassword: string;
    confirmPassword: string;
    passwordMismatch: string;
    passwordChanged: string;
    passwordAdded: string;
    // Linking feedback
    accountLinked: string;
    accountUnlinked: string;
    linkingFailed: string;
    // Workspace tab
    workspaceSettings: string;
    adminOnlyWorkspace: string;
    organizationName: string;
    workspaceName: string;
    clickToEditName: string;
    allowPublicAccess: string;
    allowedDomains: string;
    allowedDomainsPlaceholder: string;
    allowedDomainsHint: string;
    saveWorkspaceSettings: string;
    // Git sync tab
    gitSynchronization: string;
    gitSyncHint: string;
    urlColumn: string;
    lastSyncColumn: string;
    never: string;
    addNewRemote: string;
    remoteName: string;
    remoteNamePlaceholder: string;
    repositoryUrl: string;
    repositoryUrlPlaceholder: string;
    personalAccessToken: string;
    tokenPlaceholder: string;
    tokenHint: string;
    addRemote: string;
    confirmRemoveRemote: string;
    // GitHub App sync
    connectGitHub: string;
    selectRepository: string;
    gitHubAppSetup: string;
    manualSetup: string;
    selectInstallation: string;
    gitHubAppNotConfigured: string;
    autoPush: string;
    autoPushHint: string;
    pull: string;
    syncStatusIdle: string;
    syncStatusSyncing: string;
    syncStatusError: string;
    syncStatusConflict: string;
    conflictMessage: string;
    branchColumn: string;
    statusColumn: string;
    // Roles
    roleAdmin: string;
    roleEditor: string;
    roleViewer: string;
    roleOwner: string;
    roleMember: string;
    // Organization settings
    organizationMembers: string;
    organizationPreferences: string;
    organizationQuotas: string;
    maxWorkspacesPerOrg: string;
    maxMembersPerOrg: string;
    maxMembersPerWorkspace: string;
    maxTotalStorageBytes: string;
    maxTablesPerWorkspace: string;
    maxColumnsPerTable: string;
    // Workspace quotas
    workspaceQuotas: string;
    maxPages: string;
    maxStorageBytes: string;
    maxRecordsPerTable: string;
    maxAssetSizeBytes: string;
    // Quota ceiling hints (shown next to quota inputs to display the parent-imposed upper bound)
    serverCeiling: string;
    parentCeiling: string;
    inheritFromParent: string;
    quotas: string;
    orgSettingsHint: string;
    openOrgSettings: string;
    adminOnlySettings: string;
    settings: string;
    actionsColumn: string;
    confirmRemoveMember: string;
  };

  table: {
    records: string;
    table: string;
    grid: string;
    list: string;
    gallery: string;
    board: string;
    noRecords: string;
    noColumns: string;
    loadMore: string;
    deleteRecord: string;
    confirmDeleteRecord: string;
    confirmDeleteView: string;
    untitled: string;
    noImage: string;
    noGroup: string;
    addSelectColumn: string;
    newView: string;
    defaultView: string;
    all: string;
    addColumn: string;
    addRecord: string;
    addColumnFirst: string;
    columnName: string;
    columnType: string;
    typeText: string;
    typeNumber: string;
    typeCheckbox: string;
    typeDate: string;
    typeSelect: string;
    typeUser: string;
    userRemoved: string;
    typeUrl: string;
    typeEmail: string;
    sort: string;
    filter: string;
    addSort: string;
    noSorts: string;
    ascending: string;
    descending: string;
    openRecord: string;
    duplicateRecord: string;
    renameView: string;
    duplicateView: string;
    renameColumn: string;
    sortAscending: string;
    sortDescending: string;
    insertColumnLeft: string;
    insertColumnRight: string;
    deleteColumn: string;
    confirmDeleteColumn: string;
    removeSort: string;
    filterBy: string;
    removeFilter: string;
    filterApply: string;
    filterValue: string;
    opEquals: string;
    opNotEquals: string;
    opContains: string;
    opNotContains: string;
    opStartsWith: string;
    opEndsWith: string;
    opIsEmpty: string;
    opIsNotEmpty: string;
    opGt: string;
    opGte: string;
    opLt: string;
    opLte: string;
    typeMultiSelect: string;
    typePhone: string;
    hideColumn: string;
    showColumn: string;
    hiddenColumns: string;
    recordCount: string;
    groupBy: string;
    recordDetail: string;
    searchOptions: string;
    editOptions: string;
    addOption: string;
    optionPlaceholder: string;
    deleteOption: string;
    optionUsedWarning: string;
    calendarNotAvailable: string;
  };

  errors: {
    VALIDATION_FAILED: string;
    MISSING_FIELD: string;
    INVALID_FORMAT: string;
    NOT_FOUND: string;
    NODE_NOT_FOUND: string;
    TABLE_NOT_FOUND: string;
    FILE_NOT_FOUND: string;
    STORAGE_ERROR: string;
    INTERNAL_ERROR: string;
    NOT_IMPLEMENTED: string;
    CONFLICT: string;
    UNAUTHORIZED: string;
    FORBIDDEN: string;
    CANNOT_UNLINK_ONLY_AUTH: string;
    EMAIL_IN_USE: string;
    EMAIL_NOT_VERIFIED: string;
    EXPIRED: string;
    INVALID_PROVIDER: string;
    OAUTH_ERROR: string;
    PAYLOAD_TOO_LARGE: string;
    PROVIDER_ALREADY_LINKED: string;
    PROVIDER_NOT_LINKED: string;
    QUOTA_EXCEEDED: string;
    RATE_LIMIT_EXCEEDED: string;
    unknown: string;
    sessionExpired: string;
    titleRequired: string;
    failedToLoad: string;
    failedToSave: string;
    recordDraft: string;
    recordHistoryConflict: string;
    recordYourChanges: string;
    recordCurrent: string;
    recordReview: string;
    recordReplace: string;
    recordDiscard: string;
    viewRecovery: string;
    discardViewChanges: string;
    failedToDelete: string;
    failedToCreate: string;
    failedToSwitch: string;
    failedToInvite: string;
    failedToUpdateRole: string;
    failedToAddRemote: string;
    failedToRemoveRemote: string;
    failedToMove: string;
    pushFailed: string;
    pullFailed: string;
    autoSaveFailed: string;
    noAccessToOrg: string;
    noAccessToWs: string;
    failedToRemoveMember: string;
  };

  success: {
    roleUpdated: string;
    personalSettingsSaved: string;
    workspaceSettingsSaved: string;
    orgSettingsSaved: string;
    remoteAdded: string;
    remoteRemoved: string;
    pushSuccessful: string;
    pullSuccessful: string;
    gitHubAppConfigured: string;
    memberRemoved: string;
  };

  pwa: {
    installTitle: string;
    installMessage: string;
    installButton: string;
    dismissButton: string;
  };

  notionImport: {
    started: string;
    title: string;
    description: string;
    notionToken: string;
    notionTokenPlaceholder: string;
    setupTitle: string;
    step1Header: string;
    step1a: string;
    step1b: string;
    step1c: string;
    step1d: string;
    step2Header: string;
    step2a: string;
    step2b: string;
    step3Header: string;
    step3a: string;
    step3b: string;
    createIntegration: string;
    startImport: string;
    importing: string;
    cancel: string;
    // Status
    statusRunning: string;
    statusCompleted: string;
    statusFailed: string;
    statusCancelled: string;
    // Progress banner
    importInProgress: string;
    importCompleted: string;
    importFailed: string;
    importCancelled: string;
    // Stats
    pagesImported: string;
    databasesImported: string;
    recordsImported: string;
    assetsImported: string;
    errorsEncountered: string;
    dismiss: string;
  };
  slashMenu: {
    noResults: string;
    paragraph: string;
    heading1: string;
    heading2: string;
    heading3: string;
    bulletList: string;
    orderedList: string;
    taskList: string;
    blockquote: string;
    codeBlock: string;
    divider: string;
    subpage: string;
    untitledSubpage: string;
  };

  notifications: {
    title: string;
    markAllRead: string;
    empty: string;
    loadMore: string;
    enablePush: string;
    pushDenied: string;
    pushEnabled: string;
    preferences: string;
    channelEmail: string;
    channelWeb: string;
    typeOrgInvite: string;
    typeWsInvite: string;
    typeMemberJoined: string;
    typeMemberRemoved: string;
    typePageMention: string;
    typePageEdited: string;
    timeJustNow: string;
    timeMinutesAgo: string;
    timeHoursAgo: string;
    timeDaysAgo: string;
  };

  server: {
    title: string;
    serverSettings: string;
    smtpConfiguration: string;
    smtpHost: string;
    smtpPort: string;
    smtpUsername: string;
    smtpPassword: string;
    smtpPasswordHint: string;
    smtpFrom: string;
    quotas: string;
    maxRequestBodyBytes: string;
    maxSessionsPerUser: string;
    maxTablesPerWorkspace: string;
    maxColumnsPerTable: string;
    maxRecordsPerTable: string;
    maxPages: string;
    maxStorageBytes: string;
    maxOrganizations: string;
    maxWorkspaces: string;
    maxUsers: string;
    maxTotalStorageBytes: string;
    maxAssetSizeBytes: string;
    maxEgressBandwidthBps: string;
    rateLimits: string;
    rateLimitsHint: string;
    authRatePerMin: string;
    writeRatePerMin: string;
    readAuthRatePerMin: string;
    readUnauthRatePerMin: string;
    saveConfiguration: string;
    configurationSaved: string;
    smtpEnabled: string;
    smtpDisabled: string;
    // Dashboard tab
    dashboard: string;
    totalUsers: string;
    totalOrganizations: string;
    totalWorkspaces: string;
    totalStorage: string;
    totalStorageHint: string;
    dataDirectory: string;
    dataDirectoryHint: string;
    activeSessions: string;
    organizationName: string;
    workspaceName: string;
    members: string;
    pages: string;
    storage: string;
    created: string;
    gitCommits: string;
    requestMetrics: string;
    serverUptime: string;
    authRequests: string;
    writeRequests: string;
    readAuthRequests: string;
    readUnauthRequests: string;
    reqPerMin: string;
    refresh: string;
  };

  sse: {
    externalChange: string;
    refreshContent: string;
    dismissNotice: string;
    connected: string;
    reconnecting: string;
  };

  voice: VoiceMessages & {
    authorizationFailed: string;
    setupFailed: string;
  };

  /** Sizes in binary multiples; {{value}} is the locale-formatted number. */
  units: {
    bytes: string;
    kilobytes: string;
    megabytes: string;
    gigabytes: string;
    terabytes: string;
  };
}
