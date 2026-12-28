import { defineConfig } from 'vitest/config'

export default defineConfig({
  test: {
    environment: 'node',
    include: ['test/**/*.test.ts'],
    // A fake-mode timeout case waits up to two seconds on purpose.
    testTimeout: 15_000,
    coverage: {
      provider: 'v8',
      include: ['src/**/*.ts'],
      reporter: ['text', 'text-summary'],
      // The CI gate of milestone 44b: at least 80 percent.
      thresholds: { lines: 80, statements: 80, functions: 80, branches: 80 },
    },
  },
})
