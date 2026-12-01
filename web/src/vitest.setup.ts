import { configure } from "@testing-library/dom";

// The tests also run beside those of the other parts, under `make test`.
// A busy machine takes seconds to show the first screen of a test file.
configure({ asyncUtilTimeout: 10_000 });
