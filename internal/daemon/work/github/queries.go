package github

const issueFields = `__typename number title state stateReason createdAt updatedAt closedAt
 repository { nameWithOwner }
 assignees(first:1) { nodes { login } }
 labels(first:20) { nodes { name } }
 parent { number repository { nameWithOwner } }
 blockedBy(first:50) { nodes { number state repository { nameWithOwner } } pageInfo { hasNextPage } }`

const repositoryQuery = `query CodeATCIssues($filter:String!,$first:Int!,$after:String) {
 search(type:ISSUE,query:$filter,first:$first,after:$after) {
  issueCount pageInfo { hasNextPage endCursor } nodes { ... on Issue { ` + issueFields + ` } }
 }
}`

const projectFields = `projectV2(number:$number) {
 field(name:"Status") { ... on ProjectV2SingleSelectField { options { name } } }
 items(first:$first,after:$after,archivedStates:[ARCHIVED,NOT_ARCHIVED]) {
  totalCount pageInfo { hasNextPage endCursor }
  nodes { fieldValueByName(name:"Status") { ... on ProjectV2ItemFieldSingleSelectValue { name } }
   content { ... on Issue { ` + issueFields + ` } }
  }
 }
}`
const userProjectQuery = `query CodeATCProject($owner:String!,$number:Int!,$first:Int!,$after:String) { owner:user(login:$owner) { ` + projectFields + ` } }`
const orgProjectQuery = `query CodeATCProject($owner:String!,$number:Int!,$first:Int!,$after:String) { owner:organization(login:$owner) { ` + projectFields + ` } }`
const detailQuery = `query CodeATCIssue($owner:String!,$repo:String!,$number:Int!) {
 repository(owner:$owner,name:$repo) { issue(number:$number) { ` + issueFields + ` body } }
}`
