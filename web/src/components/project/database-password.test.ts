import { describe, expect, test } from 'vitest'

import { databasePasswordProblem, generateDatabasePassword } from './database-password'

describe('database passwords', () => {
  test('generated ones are letters and digits, and pass the check', () => {
    const seen = new Set<string>()
    for (let i = 0; i < 50; i++) {
      const pw = generateDatabasePassword()
      expect(pw).toMatch(/^[A-Za-z0-9]{24}$/)
      expect(databasePasswordProblem(pw)).toBeNull()
      seen.add(pw)
    }
    expect(seen.size).toBe(50)
  })

  test('the check matches the backend', () => {
    expect(databasePasswordProblem('')).toBeNull() // Supermixer makes one
    expect(databasePasswordProblem('it\'s "q" \\ $HOME #x')).toBeNull()
    expect(databasePasswordProblem('short')).not.toBeNull()
    expect(databasePasswordProblem('a'.repeat(129))).not.toBeNull()
    expect(databasePasswordProblem('tab\there-and-more')).not.toBeNull()
    expect(databasePasswordProblem('café-au-lait-please')).not.toBeNull()
  })
})
