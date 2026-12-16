package execenv

// The Codex Windows temp-SID optimization was removed: it seeded one writable
// capability SID into multiple task homes via a shared file under the user's
// Codex home. Windows sandbox execution may then let a task write into another
// task's temp directory. Use Codex's per-task capabilities until temp grants
// can be scoped to short-lived, task-private temp directories with safe cleanup.
