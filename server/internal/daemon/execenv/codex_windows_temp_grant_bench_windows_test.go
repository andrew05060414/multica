package execenv

// The synthetic Windows ACL benchmark for shared Codex temp capabilities was
// removed with the optimization: it modeled repeated grants, but did not test
// task isolation, permission scope, cleanup, or the real Codex sandbox path.
