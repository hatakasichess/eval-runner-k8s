variable "cluster_name" {
  description = "Name of the kind cluster."
  type        = string
  default     = "eval-runner"
}

variable "node_image" {
  description = "Node image of kind, with its digest. Version 1.31 or later: older ones do not enforce a NetworkPolicy."
  type        = string
  default     = "kindest/node:v1.37.0@sha256:a1ed56cfb0e7b93589bdf97c8cd566405a265939e3620fc4f5de89adff580ae5"
}

variable "namespace" {
  description = "Namespace for the evaluation Jobs."
  type        = string
  default     = "evals"
}

variable "kubeconfig_path" {
  description = "Where to write the kubeconfig of the new cluster. The default file of kubectl is not touched."
  type        = string
  default     = "./kubeconfig"
}

variable "max_pods" {
  description = "Most pods at the same time. The hard limit behind the option --parallel of the runner."
  type        = number
  default     = 12

  validation {
    condition     = var.max_pods >= 1 && var.max_pods <= 50
    error_message = "One node of kind takes between 1 and 50 of these pods."
  }
}

variable "max_cpu" {
  description = "Sum of the CPU limits of all evaluation pods."
  type        = string
  default     = "8"
}

variable "max_memory" {
  description = "Sum of the memory limits of all evaluation pods."
  type        = string
  default     = "3Gi"
}

variable "max_processes" {
  description = "Most processes and threads in one pod."
  type        = number
  default     = 256
}
