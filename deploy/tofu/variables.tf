variable "name" {
  type    = string
  default = "quick-ticket"
}

variable "region" {
  description = "Canadian region for data residency."
  type        = string
  default     = "ca-central-1"
  validation {
    condition     = contains(["ca-central-1", "ca-west-1"], var.region)
    error_message = "Data must stay in Canada: use ca-central-1 or ca-west-1."
  }
}

variable "availability_zone" {
  type    = string
  default = "ca-central-1a"
}

variable "arch" {
  description = "amd64 or arm64 (must match instance_type)."
  type        = string
  default     = "arm64"
}

variable "instance_type" {
  type    = string
  default = "c7g.large"
}

variable "image" {
  description = "Container image for quick-ticket (built from the repo Dockerfile)."
  type        = string
}

variable "domain" {
  description = "DNS name pointing at the elastic IP; Caddy obtains a certificate for it."
  type        = string
}

variable "allowed_cidrs" {
  description = "Who may reach the API over HTTPS."
  type        = list(string)
  default     = ["0.0.0.0/0"]
}

variable "sync_mode" {
  description = "full (fsync per commit; survives power loss) or normal (survives process crash only)."
  type        = string
  default     = "full"
}

variable "data_volume_type" {
  type    = string
  default = "gp3"
}

variable "data_volume_iops" {
  description = "Used for io2 volumes."
  type        = number
  default     = 10000
}

variable "data_volume_gb" {
  type    = number
  default = 50
}

variable "backup_retention_days" {
  type    = number
  default = 30
}
