output "cluster_name" {
  value = kind_cluster.this.name
}

output "namespace" {
  value = kubernetes_namespace_v1.evals.metadata[0].name
}

output "runner_user" {
  description = "For the option --as of the runner."
  value       = "system:serviceaccount:${var.namespace}:${kubernetes_service_account_v1.runner.metadata[0].name}"
}
