// A small agent that reports a run to AgentPulse, like sdk/python/example.py.
//
// It plans, calls a flaky tool that times out three times, retries, reflects and finishes. With
// the rule from docs/archived/milestones/milestone-31.md (attempt above 3), the fourth attempt
// raises an alert. Then it sends one plain notification.
//
//   AGENTPULSE_URL=http://localhost:8080 AGENTPULSE_API_KEY=local-dev-key npm run example
//
// Then open the Traces screen in the console, or read the run back:
//
//   curl -H "X-API-Key: $AGENTPULSE_API_KEY" http://localhost:8080/api/traces

import { AgentPulse } from './src/index.js'

/** Stands in for a real tool: it fails until the fourth attempt. */
async function flakySearch(attempt: number): Promise<string> {
  if (attempt < 4) throw new Error('search timed out after 30 s')
  return 'three relevant results'
}

async function main(): Promise<number> {
  const baseUrl = process.env['AGENTPULSE_URL'] ?? 'http://localhost:8080'
  const apiKey = process.env['AGENTPULSE_API_KEY']
  if (!apiKey) {
    console.error('Set AGENTPULSE_API_KEY (and AGENTPULSE_URL if the service is not on localhost:8080).')
    return 2
  }

  const pulse = new AgentPulse({ baseUrl, apiKey, agentName: 'researcher' })
  const traceId = await pulse.withRun(async (run) => {
    console.log('run', run.traceId)
    await run.plan({ tokensIn: 620, tokensOut: 140, costUsd: 0.0041, durationMs: 1200 })

    for (let attempt = 1; attempt <= 4; attempt += 1) {
      if (attempt > 1) await run.retry(attempt, { toolName: 'web_search' })
      try {
        const hits = await run.tool('web_search', () => flakySearch(attempt), { attempt, confidence: 0.62 })
        console.log('  attempt', attempt, '->', hits)
      } catch (error) {
        console.log('  attempt', attempt, 'failed:', (error as Error).message)
      }
    }

    await run.reflect({ tokensIn: 900, tokensOut: 310, costUsd: 0.0087 })
    return run.traceId
  })

  const trace = await pulse.trace(traceId)
  if (trace) console.log('status:', trace['status'], '| steps:', trace['steps'], '| retries:', trace['retries'])

  const answer = await pulse.notify({ agentName: 'researcher', title: 'Report ready', message: 'The weekly report is ready.' })
  console.log('notify:', answer?.status ?? 'not sent')
  return 0
}

main().then((code) => {
  process.exitCode = code
})
