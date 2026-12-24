# Table view parts: cells, rows, field editors and values, filters, select options, column add, view tabs

Generated from first-line comments by `scripts/update_agents_file_index.py`. Do not edit below the heading.

- `AddColumnDropdown.module.css`: Add column dropdown styles
- `AddColumnDropdown.tsx`: Dropdown UI for adding a new column to a table.
- `FieldEditor.module.css`: Styles for always-editable field inputs in card-style views.
- `FieldEditor.tsx`: Shared always-editable field input for card-style views (gallery, grid).
- `FieldValue.module.css`: Shared read-mode field value styles used across table views.
- `FieldValue.tsx`: Shared read-mode field renderer for all property types.
- `FilterPanel.module.css`: Positioned filter panel for per-column filtering.
- `FilterPanel.tsx`: Positioned filter panel for per-column filtering, rendered via Portal.
- `SelectOptionsEditor.module.css`: Option management panel for select/multi_select columns.
- `SelectOptionsEditor.test.tsx`: Tests select-option editing, persistence requests, usage counts, and panel dismissal.
- `SelectOptionsEditor.tsx`: Option management panel for select and multi_select columns.
- `TableCell.module.css`: Table cell styles with inline editing
- `TableCell.tsx`: Table cell component with inline editing for different property types.
- `TableRow.module.css`: Table row with drag handle styles
- `TableRow.tsx`: Shared table row wrapper with drag handle and context menu.
- `ViewTabs.module.css`: Styles for ViewTabs component - horizontal tabs for saved table views.
- `ViewTabs.tsx`: Horizontal tabs for switching between saved table views.
- `tableUtils.ts`: Shared utilities for table views.
